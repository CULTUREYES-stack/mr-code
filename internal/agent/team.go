package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type JudgeEvent struct {
	Model string
	Kind  string
	Text  string
}

type Team struct {
	Worker       *Agent
	Judges       []*Agent
	OnJudgeEvent func(JudgeEvent)
	Stop         func()
	// stopReason carries a judge's reason back to the worker, so a stop is not
	// a silent kill: the next round reads why.
	stopReason string
}

func (t *Team) judgeRound(parent context.Context, messages []provider.Message) {
	if len(t.Judges) == 0 {
		return
	}
	msgCopy := make([]provider.Message, len(messages))
	copy(msgCopy, messages)
	// Judges read the same transcript the worker just produced, and their verdict
	// is waited for. Firing them into the dark meant a stop arrived after the
	// worker had already moved on, which is not judging: it is a comment.
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, judge := range t.Judges {
		if judge.Tools == nil {
			// A judge with no tools cannot check anything. Say so rather than
			// failing silently, which looks like a judge that found no fault.
			if t.OnJudgeEvent != nil {
				t.OnJudgeEvent(JudgeEvent{Model: judge.Model, Kind: "say", Text: "judge has no tools and cannot verify anything"})
			}
			continue
		}
		wg.Add(1)
		go func(j *Agent) {
			defer wg.Done()
			history := make([]provider.Message, len(msgCopy))
			copy(history, msgCopy)
			prompt := "Review the latest action against the locked project decisions. Reply with nothing if correct, or:\nstop: <reason> — to halt the worker\nsay: <observation> — to note an observation"
			turn, err := j.RunTurn(ctx, history, prompt)
			if err != nil {
				return
			}
			text := strings.TrimSpace(turn.AssistantText)
			switch {
			case strings.HasPrefix(text, "stop:"):
				reason := strings.TrimSpace(strings.TrimPrefix(text, "stop:"))
				if reason != "" {
					if t.OnJudgeEvent != nil {
						t.OnJudgeEvent(JudgeEvent{Model: j.Model, Kind: "stop", Text: reason})
					}
					// The worker is told why, through the reason it reads next
					// round, and stopped here rather than later.
					t.stopReason = reason
					if t.Stop != nil {
						t.Stop()
					}
				}
			case strings.HasPrefix(text, "say:"):
				obs := strings.TrimSpace(strings.TrimPrefix(text, "say:"))
				if obs != "" && t.OnJudgeEvent != nil {
					t.OnJudgeEvent(JudgeEvent{Model: j.Model, Kind: "say", Text: obs})
				}
			}
		}(judge)
	}
	wg.Wait()
}

func RunTeam(ctx context.Context, t *Team, history []provider.Message, userText string) (Turn, error) {
	if t.Worker == nil {
		return Turn{}, errors.New("team has no worker agent")
	}
	t.Worker.OnRoundComplete = func(messages []provider.Message) {
		t.judgeRound(ctx, messages)
		if t.stopReason != "" {
			// The judge stopped the work. The worker learns why and does not
			// wander; the owner sees the same line.
			t.Worker.Instructions += "\n\nA judge stopped the last action: " + t.stopReason + "\nAddress this before continuing."
			t.stopReason = ""
		}
	}
	return t.Worker.RunTurn(ctx, history, userText)
}
