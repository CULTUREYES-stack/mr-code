package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// Watch is what was seen of a check while it ran.
type Watch struct {
	Took   time.Duration
	Output string // what it printed, alone
	Cut    bool   // it printed more than is kept
	// Card asks to watch the graphics card: whether the card said anything
	// about this program, and whether it worked for it.
	Card, CardSeen, CardWorked bool
}

type watchKey struct{}

// Watching asks for what is seen of the check that runs under this context.
func Watching(ctx context.Context, seen *Watch) context.Context {
	return context.WithValue(ctx, watchKey{}, seen)
}

// watchCard looks at the graphics card until the program ends.
func (w *Watch) watchCard(pid int, ended <-chan struct{}) {
	for !w.CardWorked {
		if _, pids, ok := treeCPU(pid); ok {
			worked, seen := gpuUse(pids)
			w.CardSeen, w.CardWorked = w.CardSeen || seen, w.CardWorked || worked
		}
		select {
		case <-ended:
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// runningApp is a program started to be looked at.
type runningApp struct {
	cancel context.CancelFunc
	ended  chan struct{}
	said   agent.ToolResult
	failed error
}

// stop ends the app and gives what its command said.
func (a *runningApp) stop() string {
	a.cancel()
	<-a.ended
	return a.said.Content
}

// startApp runs a command until something answers at the address, which is
// named the way the reader knows it. refused says why it is not up.
func (p *Project) startApp(ctx context.Context, command, address, named string) (app *runningApp, refused string, err error) {
	running, stop := context.WithCancel(context.WithValue(context.WithValue(ctx, networkKey{}, true), waitsKey{}, true))
	// The command may ask the owner first; the wait counts from its start.
	begun := make(chan struct{})
	running = context.WithValue(running, begunKey{}, func() { close(begun) })
	app = &runningApp{cancel: stop, ended: make(chan struct{})}
	go func() {
		defer close(app.ended)
		app.said, app.failed = p.RunCommand(running, command, 0)
	}()
	var late <-chan time.Time
	for {
		select {
		case <-app.ended:
			stop()
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			if app.said.Content == "" && app.failed != nil {
				return nil, "", app.failed
			}
			return nil, "The app did not stay up, so there was nothing to see. What its command said:\n" + app.said.Content, nil
		case <-begun:
			begun, late = nil, time.After(lookStart)
		case <-late:
			return nil, fmt.Sprintf("The app started, but nothing answered at %s within %s. What its command said:\n%s", named, lookStart, app.stop()), nil
		case <-time.After(300 * time.Millisecond):
			if begun == nil && answers(ctx, address) {
				return app, "", nil
			}
		}
	}
}

// Ask is an address of a running program and the words it must answer with.
type Ask struct{ Address, Says string }

// Seen is what a running program did. Why says what is wrong; Unseen marks
// that it could not be looked at, which says nothing about the work.
type Seen struct {
	Facts  []string
	Why    string
	Unseen bool
}

// answerWait is how long an address may take to answer as it should, once the
// program is up.
var answerWait = 10 * time.Second

// OnThisComputer reports an address of this computer.
func OnThisComputer(address string) bool {
	target, err := url.Parse(address)
	return err == nil && target.User == nil && onThisComputer(target.Hostname())
}

// SeeRunning starts a command the owner approved with the plan, asks its
// addresses, and stops it.
// shortcut: it only asks for a page (GET) and wants a success; a request that
// sends something belongs in the task's check.
func (p *Project) SeeRunning(ctx context.Context, command string, asks []Ask) (Seen, error) {
	for _, ask := range asks {
		if !OnThisComputer(ask.Address) {
			return Seen{Why: ask.Address + " is not on this computer.", Unseen: true}, nil
		}
		if answers(ctx, ask.Address) {
			return Seen{Why: "Something else already answers at " + ask.Address + ", so what is there may not be this work. Stop it, or use a free port.", Unseen: true}, nil
		}
	}
	if p.SandboxImage != "" {
		return Seen{Why: "Commands run in a container without a network here, so nothing outside it can ask the program.", Unseen: true}, nil
	}
	app, refused, err := p.startApp(PlanCheck(ctx), command, asks[0].Address, asks[0].Address)
	if err != nil || refused != "" {
		return Seen{Why: refused}, err
	}
	defer app.stop()
	client := &http.Client{Timeout: answerWait, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(next *http.Request, before []*http.Request) error {
		if !onThisComputer(next.URL.Hostname()) || len(before) > 9 {
			return errors.New("it sends the reader on to " + next.URL.Host)
		}
		return nil
	}}
	var seen Seen
	for _, ask := range asks {
		said, ok := "", false
		for until := time.Now().Add(answerWait); !ok; {
			if said, ok = askOnce(ctx, client, ask); ok || time.Now().After(until) {
				break
			}
			select {
			case <-ctx.Done():
				return Seen{}, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
		seen.Facts = append(seen.Facts, p.Hide(ask.Address+" answered "+said))
		if !ok {
			seen.Why = fmt.Sprintf("While it ran, %s did not answer with %q.", ask.Address, ask.Says)
			break
		}
	}
	select {
	case <-app.ended:
		if seen.Why == "" {
			seen.Why = "It ended by itself while it was being looked at."
		}
	default:
	}
	log := strings.TrimSpace(app.stop())
	if len(log) > 1500 {
		log = "…" + strings.ToValidUTF8(log[len(log)-1500:], "")
	}
	if seen.Why != "" {
		seen.Why += "\nWhat it printed:\n" + log
	}
	return seen, ctx.Err()
}

// askOnce asks an address once: what it answered in a few words, and whether
// that is a success that holds what it must.
func askOnce(ctx context.Context, client *http.Client, ask Ask) (string, bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ask.Address, nil)
	if err != nil {
		return err.Error(), false
	}
	answer, err := client.Do(request)
	if err != nil {
		return "nothing: " + err.Error(), false
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(io.LimitReader(answer.Body, 1<<20))
	text := strings.Join(strings.Fields(strings.ToValidUTF8(string(body), "")), " ")
	holds := strings.Contains(text, strings.Join(strings.Fields(ask.Says), " "))
	if short := []rune(text); len(short) > 200 {
		text = string(short[:200]) + "…"
	}
	return fmt.Sprintf("%d: %s", answer.StatusCode, text), err == nil && answer.StatusCode < 300 && holds
}
