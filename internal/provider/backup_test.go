package provider

import (
	"context"
	"errors"
	"io"
	"slices"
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
		{"a wrong request is the owner's to see", &script{fails: []error{errors.New("provider returned HTTP 400: bad")}}, 1, []string{"a:x:free"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked, moves []string
			c.first.name, c.first.asked = "a", &asked
			b := &Backups{Moved: func(_, to Backup, _ error, _ time.Time) { moves = append(moves, to.Model) }}
			open := func(name string) func() (Provider, error) {
				return func() (Provider, error) { return &script{name: name, asked: &asked}, nil }
			}
			b.Set([]Backup{{Place: "a", Model: "x:free", Open: open("a")}, {Place: "a", Model: "y:free", Open: open("a")}, {Place: "b", Model: "z", Open: open("b")}})
			for range c.asks {
				_ = ask(t, b.Through(c.first, "a"), "x:free")
			}
			if !slices.Equal(asked, c.want) || !slices.Equal(moves, c.moves) {
				t.Fatalf("asked %v, told %v", asked, moves)
			}
		})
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
