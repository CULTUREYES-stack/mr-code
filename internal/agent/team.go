package agent

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type JudgeEvent struct {
	Model string
	Role  string
	Kind  string
	Text  string
}

type Team struct {
	Worker       *Agent
	Judges       []*Agent
	OnJudgeEvent func(JudgeEvent)
	ShouldAdvise func() bool
}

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
			case strings.HasPrefix(text, "stop:"):
				reason := strings.TrimSpace(strings.TrimPrefix(text, "stop:"))
				event.Kind, event.Text = "say", reason
				// Signal the worker to stop in-flight tool execution on the
				// next tool call, so a judge stop doesn't wait for a full round.
				if t.Worker != nil && t.Worker.StopCh != nil {
					select {
					case t.Worker.StopCh <- struct{}{}:
					default:
					}
				}
			case text == "":
				event.Kind, event.Text = "error", "The advisor returned no review."
			case strings.EqualFold(text, "OK"):
				event.Kind, event.Text = "ok", "No issue reported."
			default:
				event.Kind, event.Text = "say", strings.TrimSpace(strings.TrimPrefix(text, "say:"))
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
		if event.Kind == "say" && event.Text != "" {
			findings = append(findings, event.Model+": "+event.Text)
		}
	}
	return strings.Join(findings, "\n")
}

func RunTeam(ctx context.Context, t *Team, history []provider.Message, userText string) (Turn, error) {
	if t.Worker == nil {
		return Turn{}, errors.New("team has no worker agent")
	}
	base := t.Worker.Instructions
	previous := t.Worker.OnRoundComplete
	// Create a stop channel so judges can interrupt in-flight tool execution.
	stopCh := make(chan struct{}, 1)
	t.Worker.StopCh = stopCh
	defer func() {
		t.Worker.Instructions, t.Worker.OnRoundComplete = base, previous
		t.Worker.StopCh = nil
		close(stopCh)
	}()
	t.Worker.OnRoundComplete = func(messages []provider.Message) {
		if previous != nil {
			previous(messages)
		}
		if t.ShouldAdvise != nil && !t.ShouldAdvise() {
			return
		}
		t.Worker.Instructions = base
		const question = "Diagnose the latest failed action against the locked plan. Use read-only tools if needed. Suggest one evidence-based next step. If you have nothing to add, reply OK. The worker follows the blueprint and its checks."
		if advice := t.Consult(ctx, messages, question); advice != "" {
			t.Worker.Instructions += "\n\nAdvisor feedback:\n" + advice + "\nCheck the advice against the current files and blueprint before acting."
		}
	}
	return t.Worker.RunTurn(ctx, history, userText)
}
