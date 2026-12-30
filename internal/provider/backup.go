package provider

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// A short refusal is waited for on the same model; a longer one, or the
// third in a row, hands the work to the next.
const (
	shortWait = 20 * time.Second
	busyTries = 3
	restFirst = 2 * time.Minute
	restMost  = 30 * time.Minute
)

// Backup is a model the owner lets go on when another has run out.
type Backup struct {
	// Place is its provider's address: the same model ID at two providers is
	// two models.
	Place, Model string
	// Room is how much conversation one request to it can carry, in bytes.
	Room int
	Open func() (Provider, error)
}

// Backups is the owner's list, in their order, and what has run out. Every
// role's connection shares one, so a model that ran out for the Coder is not
// asked again by an advisor.
type Backups struct {
	// Moved is told when another model answers for the one asked for, and
	// why; back on the asked one, to is that model and why is nil.
	Moved func(model, to Backup, why error, until time.Time)
	// Refused is told when a backup itself cannot be used and is passed over.
	Refused func(model Backup, why error)

	mu    sync.Mutex
	list  []Backup
	open  map[string]Provider
	out   map[string]time.Time
	busy  map[string]int
	rests map[string]int
	now   map[string]Backup
	told  map[string]string
	why   map[string]error // each one's last refusal
}

// Set replaces the list; what ran out stays known.
func (b *Backups) Set(list []Backup) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list, b.open = list, map[string]Provider{}
	if b.out == nil {
		b.out, b.busy, b.rests = map[string]time.Time{}, map[string]int{}, map[string]int{}
		b.now, b.told, b.why = map[string]Backup{}, map[string]string{}, map[string]error{}
	}
	// One taken off the list no longer answers for anybody.
	for own, to := range b.now {
		if to.key() != own && !slices.ContainsFunc(list, func(have Backup) bool { return have.key() == to.key() }) {
			delete(b.now, own)
		}
	}
}

// broken rests a backup that cannot even be opened.
func (b *Backups) broken(m Backup, err error) {
	b.mu.Lock()
	b.out[m.key()] = time.Now().Add(restMost)
	b.mu.Unlock()
	if b.Refused != nil {
		b.Refused(m, err)
	}
}

// Through is a connection whose requests go to the backup models, in order,
// while the model they name has run out.
func (b *Backups) Through(first Provider, place string) Provider {
	return relay{first: first, place: place, shared: b}
}

// Serving is the model that answers now for the one asked for.
func (b *Backups) Serving(place, model string) Backup {
	b.mu.Lock()
	defer b.mu.Unlock()
	own := Backup{Place: place, Model: model}
	if to, ok := b.now[own.key()]; ok {
		return to
	}
	return own
}

func (b Backup) key() string { return b.Place + "\x00" + b.Model }

// allowance is the one count a provider keeps for all its free models.
func (b Backup) allowance() string {
	if strings.HasSuffix(b.Model, ":free") {
		return b.Place + "\x00:free"
	}
	return ""
}

// rested reports that a model may be asked; b.mu is held.
func (b *Backups) rested(m Backup) bool {
	now := time.Now()
	return !now.Before(b.out[m.key()]) && (m.allowance() == "" || !now.Before(b.out[m.allowance()]))
}

func (b *Backups) usable(m Backup) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rested(m)
}

// until is how long a model still rests.
func (b *Backups) until(m Backup) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return max(0, time.Until(b.out[m.key()]), time.Until(b.out[m.allowance()]))
}

// pick is the model to ask now, or false when every one has run out.
func (b *Backups) pick(own Backup) (Backup, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rested(own) {
		return own, true
	}
	for _, next := range b.list {
		if next.key() != own.key() && b.rested(next) {
			return next, true
		}
	}
	return own, false
}

// failed notes a refusal and reports whether another model should go on.
func (b *Backups) failed(own, asked Backup, err error) bool {
	var wait time.Duration
	var busy *Busy
	var out *Out
	text := err.Error()
	key := asked.key()
	b.mu.Lock()
	switch {
	case errors.As(err, &busy):
		b.busy[key]++
		if wait = busy.Wait; wait <= shortWait {
			if b.busy[key] < busyTries {
				b.mu.Unlock()
				return false
			}
			wait = min(restMost, restFirst<<min(b.rests[key], 5))
			b.rests[key]++
		}
		if busy.Shared && asked.allowance() != "" {
			key = asked.allowance()
		}
	case errors.As(err, &out) && !out.Request, strings.Contains(text, "HTTP 402"),
		asked.key() != own.key() && (strings.Contains(text, "HTTP 401") || strings.Contains(text, "HTTP 403") || strings.Contains(text, "HTTP 404") || strings.Contains(text, "HTTP 422")):
		// It cannot go on there, or a backup refuses the conversation: the
		// next one goes on.
		wait = restMost
	case out != nil, strings.Contains(text, "HTTP 422"), strings.Contains(text, "HTTP 413"):
		// The model asked for refuses this conversation: a backup goes on
		// while it rests a little; with none left, the refusal is shown.
		wait = min(restMost, restFirst<<min(b.rests[key], 5))
		b.rests[key]++
	default:
		b.mu.Unlock()
		return false
	}
	b.out[key], b.why[key], b.why[asked.key()] = time.Now().Add(wait), err, err
	b.busy[asked.key()] = 0
	b.mu.Unlock()
	if busy == nil && asked.key() != own.key() && b.Refused != nil {
		b.Refused(asked, err)
	}
	_, ok := b.pick(own)
	return ok
}

func (b *Backups) answered(asked Backup) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.busy, asked.key())
	delete(b.rests, asked.key())
}

// hand records who answers now and reports whether that changed.
func (b *Backups) hand(own, to Backup) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	before, stood := b.now[own.key()]
	b.now[own.key()] = to
	return !stood && to.key() != own.key() || stood && before.key() != to.key()
}

// tell says once who answers now, when the first reply starts.
func (b *Backups) tell(own Backup) {
	b.mu.Lock()
	to, before := b.now[own.key()], b.told[own.key()]
	if before == "" {
		before = own.key()
	}
	b.told[own.key()] = to.key()
	why, until := b.why[own.key()], b.out[own.key()]
	if shared := own.allowance(); b.out[shared].After(until) {
		why, until = b.why[shared], b.out[shared] // all its free models ran out
	}
	b.mu.Unlock()
	if to.key() == before || b.Moved == nil {
		return
	}
	if to.key() == own.key() {
		why, until = nil, time.Time{}
	}
	b.Moved(own, to, why, until)
}

func (b *Backups) provider(m Backup) (Provider, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.open[m.key()]; p != nil {
		return p, nil
	}
	p, err := m.Open()
	if err == nil {
		b.open[m.key()] = p
	}
	return p, err
}

type relay struct {
	first  Provider
	place  string
	shared *Backups
}

// Room is the model that answers now and how much conversation it was declared
// to carry, 0 when nobody said; own is the room of the one asked for.
func (r relay) Room(model string, own int) (string, int) {
	asked := Backup{Place: r.place, Model: model}
	if next, ok := r.shared.pick(asked); ok && next.key() != asked.key() {
		return next.Model, next.Room
	}
	return model, own
}

func (r relay) Stream(ctx context.Context, req Request) (Stream, error) {
	own := Backup{Place: r.place, Model: req.Model}
	var refused error
	for {
		next, ok := r.shared.pick(own)
		if !ok && refused != nil {
			return nil, refused
		}
		client, err := r.first, error(nil)
		if next.key() != own.key() {
			if client, err = r.shared.provider(next); err != nil {
				// The next one goes on; with none left, the one asked for is
				// waited for.
				r.shared.broken(next, err)
				if refused == nil {
					refused = &Busy{Wait: r.shared.until(own), Err: err}
				}
				continue
			}
			if r.shared.hand(own, next) && next.Room > 0 && Size(req.Messages) > next.Room {
				// The conversation is made to fit the new model first.
				return nil, &Busy{Next: true, Err: errors.New("the conversation is longer than " + next.Model + " can take")}
			}
		}
		if next.key() != own.key() {
			req.Effort = "" // chosen for the model it stands in for, at its provider
		}
		req.Model = next.Model
		stream, err := client.Stream(ctx, req)
		if err == nil {
			r.shared.hand(own, next)
			r.shared.tell(own)
			return &relayed{Stream: stream, shared: r.shared, own: own, asked: next}, nil
		}
		if ctx.Err() != nil || !r.shared.failed(own, next, err) {
			if ctx.Err() == nil && next.key() != own.key() && !r.shared.usable(next) {
				// No backup is left: the model asked for is waited for.
				if refused == nil {
					refused = &Busy{Wait: r.shared.until(own), Err: err}
				}
				return nil, refused
			}
			return nil, err
		}
		if refused == nil {
			refused = err
		}
	}
}

// relayed watches a reply for a refusal that comes in the middle of it.
type relayed struct {
	Stream
	shared     *Backups
	own, asked Backup
}

func (s *relayed) Next(ctx context.Context) (Event, error) {
	event, err := s.Stream.Next(ctx)
	switch {
	case err == nil:
		if s.asked.key() != s.own.key() {
			event.ServedBy = strings.TrimSpace(s.asked.Model + " " + event.ServedBy)
			asked := s.asked
			event.StoodIn = &asked
		}
	case errors.Is(err, io.EOF):
		s.shared.answered(s.asked)
	case ctx.Err() == nil:
		if s.shared.failed(s.own, s.asked, err) {
			err = &Busy{Next: true, Err: err}
		} else if s.asked.key() != s.own.key() && !s.shared.usable(s.asked) {
			// No backup is left: the model asked for is waited for.
			err = &Busy{Wait: s.shared.until(s.own), Err: err}
		}
	}
	return event, err
}

// Size is about how much room messages take in a request, in bytes.
func Size(messages []Message) int {
	total := 0
	for _, m := range messages {
		own, replay := len(m.Content), 0
		for _, call := range m.ToolCalls {
			own += len(call.Name) + len(call.Arguments)
		}
		if m.Replay != nil {
			for _, item := range m.Replay.Items {
				replay += len(item)
			}
			if m.Replay.Beside {
				own, replay = own+replay, 0
			}
		}
		// An image costs about as much as a few pages of text.
		total += max(own, replay) + 6000*len(m.Images)
	}
	return total
}
