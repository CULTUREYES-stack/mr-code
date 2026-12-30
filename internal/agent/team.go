package agent

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// JudgeEvent is one step of a team member's work, shown to the owner.
type JudgeEvent struct {
	Model string
	Role  string
	Kind  string
	Text  string
}

// Team is the set of advisors Main consults at once.
type Team struct {
	// MustOpen: an answer counts only from one that opened something.
	MustOpen     bool
	Validate     func(string) error // check on an advisor's answer
	Judges       []*Agent
	OnJudgeEvent func(JudgeEvent)
	// Earlier is what an advisor still has of its last reading, Keep what it
	// has after this one. nil: each reading starts new.
	Earlier func(model string) []provider.Message
	Keep    func(model string, messages []provider.Message)
	// Enclose is what goes with the question to one advisor, before it. It
	// does not count as opening a file.
	Enclose func(ctx context.Context, model string) string
}

// Consult asks every advisor the same question at once and returns every
// outcome to Main, failures included, so Main never mistakes a failed advisor
// for one with nothing to add.
func (t *Team) Consult(ctx context.Context, messages []provider.Message, question string) Reading {
	if len(t.Judges) == 0 {
		return Reading{}
	}
	var wg sync.WaitGroup
	var shown sync.Mutex
	outcomes := make([]JudgeEvent, len(t.Judges))
	for i, judge := range t.Judges {
		if t.OnJudgeEvent != nil {
			shown.Lock()
			t.OnJudgeEvent(JudgeEvent{Model: judge.Model, Kind: "start", Text: question})
			shown.Unlock()
		}
		if judge.Tools == nil {
			outcomes[i] = JudgeEvent{Model: judge.Model, Kind: "error", Text: "No read-only tools are available."}
			if t.OnJudgeEvent != nil {
				shown.Lock()
				t.OnJudgeEvent(outcomes[i])
				shown.Unlock()
			}
			continue
		}
		wg.Go(func() {
			reader, opened, asked := *judge, false, question
			if t.Enclose != nil {
				asked = t.Enclose(ctx, judge.Model) + question
			}
			reader.OnToolResult = func(call provider.ToolCall, result ToolResult, err error) {
				if err == nil && result.ReadFile && !result.IsError {
					opened = true
				}
				if judge.OnToolResult != nil {
					judge.OnToolResult(call, result, err)
				}
			}
			before := messages
			if t.Earlier != nil {
				before = append(slices.Clone(messages), t.Earlier(judge.Model)...)
			}
			turn, err := reader.RunTurn(ctx, before, asked)
			if t.Keep != nil && err == nil && !turn.Paused {
				t.Keep(judge.Model, turn.Messages)
			}
			event := JudgeEvent{Model: judge.Model}
			text := strings.TrimSpace(turn.AssistantText)
			switch {
			case err != nil:
				event.Kind, event.Text = "error", err.Error()
			case turn.Paused:
				event.Kind, event.Text = "error", text
			case text == "":
				event.Kind, event.Text = "error", "The advisor returned no answer."
			case t.MustOpen && !opened:
				event.Kind, event.Text = "error", "It answered without opening a single file. It said: "+text
			case strings.EqualFold(text, "OK"):
				event.Kind, event.Text = "ok", "No issue reported."
			default:
				event.Kind, event.Text = "say", text
			}
			if t.Validate != nil && event.Kind != "error" {
				if err := t.Validate(text); err != nil {
					event.Kind, event.Text = "error", err.Error()
				}
			}
			outcomes[i] = event
			// Shown as each ends, not when the slowest does.
			if t.OnJudgeEvent != nil {
				shown.Lock()
				defer shown.Unlock()
				t.OnJudgeEvent(event)
			}
		})
	}
	wg.Wait()
	var findings []string
	reading := Reading{By: map[string]string{}}
	for _, event := range outcomes {
		switch event.Kind {
		case "say":
			reading.By[event.Model] = event.Model + ": " + event.Text
			findings = append(findings, reading.By[event.Model])
		case "ok":
			reading.By[event.Model] = event.Model + ": no issue to add."
			findings = append(findings, reading.By[event.Model])
		default:
			findings = append(findings, event.Model+" could not answer: "+event.Text)
			why, _, _ := strings.Cut(event.Text, "\n")
			reading.Unread = append(reading.Unread, event.Model+" ("+why+")")
		}
	}
	reading.Said, reading.Read = strings.Join(findings, "\n"), len(t.Judges)-len(reading.Unread)
	return reading
}

// Reading is what the advisors made of a question. One that paused, said
// nothing or failed has not read it, whatever text came back.
type Reading struct {
	By     map[string]string // what each one who read it said
	Said   string
	Read   int
	Unread []string // who could not, and why
}
