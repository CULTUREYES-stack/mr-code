package main

import (
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// A chat carried into a project goes on by itself. When it works on that
// project's open plan, it goes on inside the work; otherwise as a chat turn.
func TestACarriedChatOnTheOpenPlanGoesOnInsideTheWork(t *testing.T) {
	t.Setenv("MRCODE_NO_UPDATE", "1")
	for _, onPlan := range []bool{true, false} {
		m, _ := workerModel(t, workerBlueprint)
		m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
		if !onPlan {
			m.sessionPlan = ""
		}
		m.continueOpened = true
		m.Init()
		if !m.busy || m.continueOpened {
			t.Fatalf("onPlan=%v: the carried chat did not go on", onPlan)
		}
		if m.working != onPlan {
			t.Fatalf("onPlan=%v: working=%v", onPlan, m.working)
		}
		if onPlan && !strings.Contains(m.status, "Working") {
			t.Fatalf("work did not start: %q", m.status)
		}
	}
}
