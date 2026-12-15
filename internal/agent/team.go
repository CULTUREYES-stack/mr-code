package agent

import (
	"context"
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
	Judges       []*Agent
	OnJudgeEvent func(JudgeEvent)
}

// Consult asks every advisor the same question at once and returns every
// outcome to Main, failures included, so Main never mistakes a failed advisor
// for one with nothing to add.
func (t *Team) Consult(ctx context.Context, messages []provider.Message, question string) string {
	if len(t.Judges) == 0 {
		return ""
	}
	var wg sync.WaitGroup
	outcomes := make([]JudgeEvent, len(t.Judges))
	for i, judge := range t.Judges {
		if t.OnJudgeEvent != nil {
			t.OnJudgeEvent(JudgeEvent{Model: judge.Model, Kind: "start", Text: question})
		}
		if judge.Tools == nil {
			outcomes[i] = JudgeEvent{Model: judge.Model, Kind: "error", Text: "No read-only tools are available."}
			continue
		}
		wg.Go(func() {
			turn, err := judge.RunTurn(ctx, messages, question)
			event := JudgeEvent{Model: judge.Model}
			text := strings.TrimSpace(turn.AssistantText)
			switch {
			case err != nil:
				event.Kind, event.Text = "error", err.Error()
			case text == "":
				event.Kind, event.Text = "error", "The advisor returned no answer."
			case strings.EqualFold(text, "OK"):
				event.Kind, event.Text = "ok", "No issue reported."
			default:
				event.Kind, event.Text = "say", text
			}
			outcomes[i] = event
		})
	}
	wg.Wait()
	var findings []string
	for _, event := range outcomes {
		if t.OnJudgeEvent != nil {
			t.OnJudgeEvent(event)
		}
		switch event.Kind {
		case "say":
			findings = append(findings, event.Model+": "+event.Text)
		case "ok":
			findings = append(findings, event.Model+": no issue to add.")
		default:
			findings = append(findings, event.Model+" could not answer: "+event.Text)
		}
	}
	return strings.Join(findings, "\n")
}
