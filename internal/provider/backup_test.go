package provider

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type script struct {
	name  string
	fails []error // one for each request, nil answers
	cut   error   // ends the next answer in the middle
	asked *[]string
}

func (s *script) Stream(_ context.Context, req Request) (Stream, error) {
	*s.asked = append(*s.asked, s.name+":"+req.Model)
	if len(s.fails) > 0 {
		err := s.fails[0]
		s.fails = s.fails[1:]
		if err != nil {
			return nil, err
		}
	}
	cut := s.cut
	s.cut = nil
	return &reply{cut: cut}, nil
}

type reply struct {
	sent bool
	cut  error
}

func (r *reply) Next(context.Context) (Event, error) {
	if !r.sent {
		r.sent = true
		return Event{TextDelta: "ok"}, nil
	}
	if r.cut != nil {
		return Event{}, r.cut
	}
	return Event{}, io.EOF
}
func (r *reply) Close() error { return nil }

func ask(t *testing.T, p Provider, model string) error {
	t.Helper()
	stream, err := p.Stream(context.Background(), Request{Model: model, Messages: []Message{{Role: "user", Content: "hello"}}})
	for err == nil {
		_, err = stream.Next(context.Background())
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func TestTheNextModelGoesOnWhenOneRunsOut(t *testing.T) {
	day := &Busy{Wait: 5 * time.Hour, Shared: true, Err: errors.New("provider returned HTTP 429: free-models-per-day")}
	soon := &Busy{Err: errors.New("provider returned HTTP 429: slow down")}
	for _, c := range []struct {
		name  string
		first *script
		asks  int
		want  []string
		moves []string
	}{
		{"nothing runs out", &script{}, 1, []string{"a:x:free"}, nil},
		// The free allowance is one count: the other free model there is
		// skipped, and the next request does not ask the first again.
		{"a shared day limit", &script{fails: []error{day}}, 2, []string{"a:x:free", "b:z", "b:z"}, []string{"z"}},
		{"in the middle of a reply", &script{cut: day}, 2, []string{"a:x:free", "b:z"}, []string{"z"}},
		{"a moment is waited for", &script{fails: []error{soon}}, 2, []string{"a:x:free", "a:x:free"}, nil},
		{"the third refusal moves", &script{fails: []error{soon, soon, soon}}, 3, []string{"a:x:free", "a:x:free", "a:x:free", "a:y:free"}, []string{"y:free"}},
		{"no credit left", &script{fails: []error{errors.New("provider returned HTTP 402: no credit")}}, 1, []string{"a:x:free", "a:y:free"}, []string{"y:free"}},
		{"a wrong key is the owner's to see", &script{fails: []error{errors.New("provider returned HTTP 401: bad key")}}, 1, []string{"a:x:free"}, nil},
		{"an unknown model is the owner's to see", &script{fails: []error{errors.New("provider returned HTTP 404: no such model")}}, 1, []string{"a:x:free"}, nil},
		{"a wrong request is the owner's to see", &script{fails: []error{errors.New("provider returned HTTP 400: bad")}}, 1, []string{"a:x:free"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked, moves []string
			c.first.name, c.first.asked = "a", &asked
			shown := strings.Contains(c.name, "to see")
			b := &Backups{Moved: func(_, to Backup, _ error, _ time.Time) { moves = append(moves, to.Model) }}
			open := func(name string) func() (Provider, error) {
				return func() (Provider, error) { return &script{name: name, asked: &asked}, nil }
			}
			b.Set([]Backup{{Place: "a", Model: "x:free", Open: open("a")}, {Place: "a", Model: "y:free", Open: open("a")}, {Place: "b", Model: "z", Open: open("b")}})
			for range c.asks {
				if err := ask(t, b.Through(c.first, "a"), "x:free"); shown && err == nil {
					t.Error("the refusal was not shown")
				}
			}
			if !slices.Equal(asked, c.want) || !slices.Equal(moves, c.moves) {
				t.Fatalf("asked %v, told %v", asked, moves)
			}
		})
	}
}

// A refusal that may be about the request rests the model a little only.
func TestARefusedRequestRestsALittle(t *testing.T) {
	own := Backup{Place: "a", Model: "x"}
	for request, most := range map[bool]time.Duration{true: restFirst, false: restMost} {
		b := &Backups{}
		b.Set([]Backup{{Place: "b", Model: "z"}})
		if !b.failed(own, own, &Out{Request: request, Err: errors.New("provider returned HTTP 403: flagged")}) {
			t.Error("the backup did not go on")
		}
		if rests := b.until(own); rests > most || rests < most-time.Minute {
			t.Errorf("request %v: it rests %v", request, rests)
		}
	}
	// So does a backup that refuses it; a wrong key is no matter of the request.
	for status, most := range map[string]time.Duration{"403": restFirst, "404": restFirst, "401": restMost} {
		b, spare := &Backups{}, Backup{Place: "b", Model: "z"}
		b.Set([]Backup{spare})
		b.failed(own, spare, errors.New("provider returned HTTP "+status+": no"))
		if rests := b.until(spare); rests > most || rests < most-time.Minute {
			t.Errorf("HTTP %s: the backup rests %v", status, rests)
		}
	}
}

func TestTheFirstModelComesBack(t *testing.T) {
	var asked, moves []string
	first := &script{name: "a", asked: &asked, fails: []error{&Busy{Wait: time.Hour, Err: errors.New("HTTP 429")}}}
	b := &Backups{Moved: func(_, to Backup, why error, _ time.Time) {
		moves = append(moves, to.Model)
		if (why == nil) != (to.Model == "x") {
			t.Errorf("%s: %v", to.Model, why)
		}
	}}
	b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) { return &script{name: "b", asked: &asked}, nil }}})
	p := b.Through(first, "a")
	_ = ask(t, p, "x")
	b.out[Backup{Place: "a", Model: "x"}.key()] = time.Now()
	_ = ask(t, p, "x")
	if !slices.Equal(asked, []string{"a:x", "b:z", "a:x"}) || !slices.Equal(moves, []string{"z", "x"}) || b.Serving("a", "x").Model != "x" {
		t.Fatalf("asked %v, told %v", asked, moves)
	}
}

func TestWithEveryModelOutTheRefusalIsReturned(t *testing.T) {
	var asked []string
	out := func() error { return &Busy{Wait: time.Hour, Err: errors.New("HTTP 429")} }
	b := &Backups{}
	b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) { return &script{name: "b", asked: &asked, fails: []error{out()}}, nil }}})
	err := ask(t, b.Through(&script{name: "a", asked: &asked, fails: []error{out(), out()}}, "a"), "x")
	var busy *Busy
	if !errors.As(err, &busy) || busy.Next || busy.Wait != time.Hour {
		t.Fatalf("err=%v", err)
	}
}

// A backup whose key is refused is passed over and named, and with nothing
// left the model asked for is waited for instead of ending the work.
func TestARefusedBackupDoesNotEndTheWork(t *testing.T) {
	var asked, refused []string
	day := &Busy{Wait: time.Hour, Err: errors.New("HTTP 429")}
	b := &Backups{Refused: func(m Backup, _ error) { refused = append(refused, m.Model) }}
	b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) {
		return &script{name: "b", asked: &asked, fails: []error{nil, errors.New("provider returned HTTP 401: bad key")}}, nil
	}}})
	p := b.Through(&script{name: "a", asked: &asked, fails: []error{day}}, "a")
	if err := ask(t, p, "x"); err != nil {
		t.Fatal(err)
	}
	var busy *Busy
	if err := ask(t, p, "x"); !errors.As(err, &busy) || busy.Next || busy.Wait < 59*time.Minute {
		t.Fatalf("err=%v", err)
	}
	if !slices.Equal(refused, []string{"z"}) {
		t.Fatalf("refused %v", refused)
	}
}

// A backup whose provider refuses the conversation itself (HTTP 422, such as
// a safety screen), whether at the start or in the middle of its answer, is
// passed over, and the model asked for is waited for.
func TestABackupThatRefusesTheConversationIsPassedOver(t *testing.T) {
	refusal := errors.New(`provider returned HTTP 422: {"error":{"message":"input rejected by content safety screening"}}`)
	for _, mid := range []bool{false, true} {
		var asked, refused []string
		day := &Busy{Wait: time.Hour, Err: errors.New("HTTP 429")}
		b := &Backups{Refused: func(m Backup, _ error) { refused = append(refused, m.Model) }}
		backup := &script{name: "b", asked: &asked, fails: []error{refusal}}
		if mid {
			backup = &script{name: "b", asked: &asked, cut: refusal}
		}
		b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) { return backup, nil }}})
		err := ask(t, b.Through(&script{name: "a", asked: &asked, fails: []error{day}}, "a"), "x")
		var busy *Busy
		if !errors.As(err, &busy) || busy.Next || busy.Wait < 59*time.Minute || !slices.Equal(refused, []string{"z"}) {
			t.Fatalf("mid=%v err=%v refused=%v", mid, err, refused)
		}
	}
}

// When the model asked for refuses the conversation, a backup goes on; with
// no backup, the refusal is shown.
func TestARefusingMainHandsTheWorkToABackup(t *testing.T) {
	refusal := errors.New("provider returned HTTP 422: input rejected")
	var asked []string
	b := &Backups{}
	b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) { return &script{name: "b", asked: &asked}, nil }}})
	if err := ask(t, b.Through(&script{name: "a", asked: &asked, fails: []error{refusal}}, "a"), "x"); err != nil || !slices.Equal(asked, []string{"a:x", "b:z"}) {
		t.Fatalf("err=%v asked=%v", err, asked)
	}
	alone := &Backups{}
	alone.Set(nil)
	if err := ask(t, alone.Through(&script{name: "a", asked: &asked, fails: []error{refusal}}, "a"), "x"); err == nil || !strings.Contains(err.Error(), "HTTP 422") {
		t.Fatalf("with no backup: %v", err)
	}
}

// A backup that cannot be opened is passed over, and one taken off the list
// answers for nobody any more.
func TestABackupThatCannotOpenIsPassedOver(t *testing.T) {
	var asked []string
	first := &script{name: "first", fails: []error{errors.New("provider returned HTTP 402: no credit")}, asked: &asked}
	good := &script{name: "good", asked: &asked}
	b := &Backups{}
	b.Set([]Backup{
		{Place: "bad", Model: "b", Open: func() (Provider, error) { return nil, errors.New("no key") }},
		{Place: "good", Model: "g", Open: func() (Provider, error) { return good, nil }},
	})
	if err := ask(t, b.Through(first, "first"), "m"); err != nil || strings.Join(asked, " ") != "first:m good:g" {
		t.Fatalf("asked %v: %v", asked, err)
	}
	if b.Serving("first", "m").Model != "g" {
		t.Fatal("the backup that answers is not named")
	}
	b.Set(nil)
	if b.Serving("first", "m").Model != "m" {
		t.Fatal("a backup off the list is still named")
	}
}

// A reply says when a backup wrote it, by its own place and name, and says
// nothing when the model asked for did.
func TestAReplySaysWhenABackupStoodIn(t *testing.T) {
	var asked []string
	day := &Busy{Wait: 5 * time.Hour, Err: errors.New("provider returned HTTP 429: free-models-per-day")}
	b := &Backups{}
	b.Set([]Backup{{Place: "b", Model: "spare", Open: func() (Provider, error) { return &script{name: "b", asked: &asked}, nil }}})
	p := b.Through(&script{name: "a", asked: &asked, fails: []error{nil, day}}, "a")
	for turn, want := range []*Backup{nil, {Place: "b", Model: "spare"}} {
		stream, err := p.Stream(context.Background(), Request{Model: "x", Messages: []Message{{Role: "user", Content: "hello"}}})
		var busy *Busy
		if errors.As(err, &busy) && busy.Next {
			stream, err = p.Stream(context.Background(), Request{Model: "x", Messages: []Message{{Role: "user", Content: "hello"}}})
		}
		if err != nil {
			t.Fatal(err)
		}
		event, err := stream.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got := event.StoodIn
		if (got == nil) != (want == nil) || got != nil && (got.Place != want.Place || got.Model != want.Model) {
			t.Fatalf("answer %d: %+v (asked %v)", turn+1, got, asked)
		}
	}
}

// A level chosen for one model is never asked of the backup in its place.
func TestABackupIsNotAskedForAnotherModelsLevel(t *testing.T) {
	for model, want := range map[string]string{"z": "b:z", "x": "b:x"} { // also the same model elsewhere
		levels := map[string]string{}
		heard := func(name string, fails ...error) Provider {
			return streamed(func(req Request) (Stream, error) {
				levels[name+":"+req.Model] = req.Effort
				if len(fails) > 0 {
					return nil, fails[0]
				}
				return &reply{}, nil
			})
		}
		b := &Backups{}
		b.Set([]Backup{{Place: "b", Model: model, Open: func() (Provider, error) { return heard("b"), nil }}})
		stream, err := b.Through(heard("a", errors.New("provider returned HTTP 402: no credit")), "a").Stream(context.Background(), Request{Model: "x", Effort: "low"})
		level, told := levels[want]
		if err != nil || levels["a:x"] != "low" || !told || level != "" || len(levels) != 2 {
			t.Fatalf("%v %v", levels, err)
		}
		stream.Close()
	}
}

type streamed func(Request) (Stream, error)

func (s streamed) Stream(_ context.Context, req Request) (Stream, error) { return s(req) }

// Each model's own refusal is the reason told for it, not the last one of
// anybody.
func TestTheReasonToldIsTheModelsOwn(t *testing.T) {
	var asked []string
	why := map[string]string{}
	b := &Backups{Moved: func(model, _ Backup, err error, _ time.Time) { why[model.Model] = err.Error() }}
	good := &script{name: "good", asked: &asked}
	b.Set([]Backup{{Place: "good", Model: "g", Open: func() (Provider, error) { return good, nil }}})
	b.failed(Backup{Place: "p", Model: "one"}, Backup{Place: "p", Model: "one"}, errors.New("HTTP 402: one"))
	b.failed(Backup{Place: "p", Model: "two"}, Backup{Place: "p", Model: "two"}, errors.New("HTTP 402: two"))
	for _, model := range []string{"one", "two"} {
		if err := ask(t, b.Through(good, "p"), model); err != nil {
			t.Fatal(err)
		}
	}
	if why["one"] != "HTTP 402: one" || why["two"] != "HTTP 402: two" {
		t.Fatalf("told %v", why)
	}
}

// A backup with less room gets the conversation only once it fits, and its
// room is the one told. A backup that cannot be used is left for the next.
func TestABackupsRoomAndRefusals(t *testing.T) {
	var asked []string
	first := &script{name: "a", asked: &asked, fails: []error{&Busy{Wait: time.Hour, Err: errors.New("HTTP 429")}}}
	bad := &script{name: "bad", asked: &asked, fails: []error{errors.New("provider returned HTTP 403: not yours")}}
	b := &Backups{}
	b.Set([]Backup{{Place: "bad", Model: "w", Open: func() (Provider, error) { return bad, nil }}, {Place: "b", Model: "z", Room: 100, Open: func() (Provider, error) { return &script{name: "b", asked: &asked}, nil }}})
	p := b.Through(first, "a")
	room := p.(interface {
		Room(string, int) (string, int)
	})
	if who, got := room.Room("x", 900); who != "x" || got != 900 {
		t.Errorf("its own room is %d", got)
	}
	long := Request{Model: "x", Messages: []Message{{Role: "user", Content: strings.Repeat("word ", 100)}}}
	_, err := p.Stream(context.Background(), long)
	var busy *Busy
	if !errors.As(err, &busy) || !busy.Next || slices.Contains(asked, "b:z") {
		t.Fatalf("a conversation too long was sent: %v, asked %v", err, asked)
	}
	if who, got := room.Room("x", 900); who != "z" || got != 100 {
		t.Errorf("the room told is %d", got)
	}
	if err := ask(t, p, "x"); err != nil || !slices.Equal(asked, []string{"a:x", "bad:w", "b:z"}) {
		t.Fatalf("%v, asked %v", err, asked)
	}
}

// A model that stays busy rests twice as long each time, up to a limit.
func TestABusyModelRestsLongerEachTime(t *testing.T) {
	m, b := Backup{Place: "a", Model: "x"}, &Backups{}
	b.Set(nil)
	var last time.Duration
	for range 12 {
		for range busyTries {
			b.failed(m, m, &Busy{Err: errors.New("HTTP 429")})
		}
		rest := time.Until(b.out[m.key()])
		if rest > restMost || last > 0 && rest < last-time.Second {
			t.Fatalf("rests %s after %s", rest, last)
		}
		if last == 0 && rest > restFirst {
			t.Fatalf("the first rest is %s", rest)
		}
		last = rest
	}
	if last < min(restMost, 2*restFirst)-time.Second {
		t.Fatalf("it never rests longer than %s", last)
	}
}

// Many turns share one list of backups.
func TestBackupsAreSharedBetweenTurns(t *testing.T) {
	b := &Backups{Moved: func(_, _ Backup, _ error, _ time.Time) {}}
	good := streamed(func(Request) (Stream, error) { return &reply{}, nil })
	out := streamed(func(Request) (Stream, error) { return nil, &Busy{Wait: time.Hour, Err: errors.New("HTTP 429")} })
	b.Set([]Backup{{Place: "b", Model: "z", Open: func() (Provider, error) { return good, nil }}})
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			for range 20 {
				if err := ask(t, b.Through(out, "a"), "x"); err != nil {
					t.Error(err)
				}
				b.Serving("a", "x")
			}
		})
	}
	wait.Wait()
}
