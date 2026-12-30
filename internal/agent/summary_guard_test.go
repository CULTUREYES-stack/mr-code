package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type oneSaying struct{ said string }

func (s *oneSaying) Next(context.Context) (provider.Event, error) {
	if s.said == "" {
		return provider.Event{}, io.EOF
	}
	event := provider.Event{TextDelta: s.said}
	s.said = ""
	return event, nil
}
func (s *oneSaying) Close() error { return nil }

type saysInTurn struct {
	words []string
	asked int
}

func (s *saysInTurn) Stream(context.Context, provider.Request) (provider.Stream, error) {
	said := s.words[min(s.asked, len(s.words)-1)]
	s.asked++
	return &oneSaying{said: said}, nil
}

// A step of the work never takes the place of the conversation: the summary
// is asked for again, and without one the conversation stays.
func TestAStepIsNoSummary(t *testing.T) {
	steps := []string{
		"<｜DSML｜ calls> <｜DSML｜ invoke name=\"Bash\">",
		"Let me check.\n[called run_command] {\"command\":\"ls\"}",
		"[run_command] {\"command\": \"ls\"}",
		"<called read_file, path=/a/b.md> </called read_file>",
	}
	talk := []provider.Message{{Role: "user", Content: "Build it."}, {Role: "assistant", Content: "Yes."}, {Role: "user", Content: "In blue."}}
	for _, step := range steps {
		again := &saysInTurn{words: []string{step, "The owner wants it blue."}}
		a := Agent{Provider: again, Model: "m"}
		out, _, err := a.Compact(t.Context(), talk, "")
		if err != nil || again.asked != 2 || !strings.Contains(out[len(out)-1].Content, "wants it blue") {
			t.Errorf("%q: asked %d, %v", step, again.asked, err)
		}
		never := &saysInTurn{words: []string{step}}
		a.Provider = never
		if _, _, err := a.Compact(t.Context(), talk, ""); !errors.Is(err, errNoSummary) || never.asked != 3 {
			t.Errorf("%q kept as the memory: asked %d, %v", step, never.asked, err)
		}
	}
	// Neither does a tool that is really called, with words or without.
	for _, words := range []string{"", "Let me look first."} {
		asked := 0
		a := Agent{Model: "m", Provider: eachAsk(func() provider.Event {
			if asked++; asked > 1 {
				return provider.Event{TextDelta: "The owner wants it blue."}
			}
			return provider.Event{TextDelta: words, ToolCalls: []provider.ToolCall{{ID: "c", Name: "run"}}}
		})}
		if out, _, err := a.Compact(t.Context(), talk, ""); err != nil || asked != 2 || !strings.Contains(out[len(out)-1].Content, "wants it blue") {
			t.Errorf("a call with %q: asked %d, %v", words, asked, err)
		}
	}
	for _, fine := range []string{"The owner asked for run_command to be explained. Tests: `go test`.", "Done: [read_file] was named in task 3.", "Example:\n```\n[called x_y] {}\n```\nThat is all."} {
		if tookAStep(fine) {
			t.Errorf("a real summary is refused: %q", fine)
		}
	}
}

func TestTheRoomARefusalNames(t *testing.T) {
	for words, want := range map[string]int{
		"prompt is too long: 215000 tokens > 200000 maximum":                           200000,
		"This model's maximum context length is 65,536 tokens. However, you requested": 65536,
		"the request exceeds the available context size (4096 tokens)":                 4096,
		"input rejected": 0,
	} {
		if got := roomSaid(errors.New(words)); got != want {
			t.Errorf("%q: %d, want %d", words, got, want)
		}
	}
}
