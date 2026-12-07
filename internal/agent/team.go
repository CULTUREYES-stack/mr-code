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
}

func (t *Team) judgeRound(parent context.Context, messages []provider.Message) {
	if len(t.Judges) == 0 {
		return
	}
	msgCopy := make([]provider.Message, len(messages))
	copy(msgCopy, messages)
	// Judges review detached from the worker: they get their own timeout so a
	// hung judge cannot leak, but judgeRound returns immediately and never
	// makes the worker wait. The context is cancelled once all judges finish.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	var wg sync.WaitGroup
	for _, judge := range t.Judges {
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
	go func() {
		wg.Wait()
		cancel()
	}()
}

func RunTeam(ctx context.Context, t *Team, history []provider.Message, userText string) (Turn, error) {
	if t.Worker == nil {
		return Turn{}, errors.New("team has no worker agent")
	}
	t.Worker.OnRoundComplete = func(messages []provider.Message) {
		t.judgeRound(ctx, messages)
	}
	return t.Worker.RunTurn(ctx, history, userText)
}
