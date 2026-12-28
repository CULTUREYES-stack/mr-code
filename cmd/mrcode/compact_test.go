package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// /compact is a command in the list, waits while work runs, and its result
// replaces the conversation the model sees, with the count in the notice.
func TestCompactCommand(t *testing.T) {
	listed := false
	for _, c := range slashCommands {
		listed = listed || c.Name == "compact"
	}
	if !listed {
		t.Fatal("/compact is not in the command list")
	}
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.sessionPath = m.stateDir + "/chat.json"
	m.busy = true
	m.runCommandNow("/compact keep the API decisions")
	if said := blockText(m); !strings.Contains(said, "/compact") || strings.Contains(said, "Not summarized") {
		t.Fatalf("/compact during work: %q", said)
	}
	m.busy = false
	m.Update(compactMsg{err: errors.New("no answer")})
	if said := blockText(m); !strings.Contains(said, "Not summarized") {
		t.Fatalf("a summary that failed was not told: %q", said)
	}
	summary := []provider.Message{{Role: "user", Note: true, Summary: true, Content: "Mr. Code: Summary"}, {Role: "user", Content: "Now the docs."}}
	m.Update(compactMsg{messages: summary, covered: 4})
	last := m.blocks[len(m.blocks)-1]
	if len(m.messages) != 2 || !strings.Contains(last.body, "4 messages") {
		t.Fatalf("messages %d, notice %q", len(m.messages), last.body)
	}
}
