package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// A key typed while he works, or brought in by any other way, is in no saved
// chat, no list of earlier messages and no log; it reaches the model by name.
func TestATypedKeyIsKeptNowhere(t *testing.T) {
	const key = "sk_live_FaKe0FaKe1FaKe2FaKe3"
	ownSettings(t)
	m := serverModel(t)
	m.steer = make(chan string, 4)
	if !m.passOn("use " + key) {
		t.Fatal("the message was not taken")
	}
	if sent := <-m.steer; strings.Contains(sent, key) || !strings.Contains(sent, "FOUND_KEY_") {
		t.Errorf("sent to the turn: %q", sent)
	}
	m.saveHistory("use " + key)
	oldLog, oldHide := logPath, logHide
	t.Cleanup(func() { logPath, logHide = oldLog, oldHide })
	logPath, logHide = filepath.Join(m.stateDir, "test.log"), m.project.Hide
	logEvent("tool", "ran with "+key, nil)
	messages := []provider.Message{{Role: "user", Content: "use " + key}, {Role: "tool", Content: "saw " + key}}
	if err := m.saveSession(messages); err != nil {
		t.Fatal(err)
	}
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "advisor " + key}}, filepath.Join(m.stateDir, "advisor.json")); err != nil {
		t.Fatal(err)
	}
	seen := 0
	_ = filepath.WalkDir(m.stateDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			data, _ := os.ReadFile(path)
			seen++
			if strings.Contains(string(data), key) {
				t.Errorf("%s holds the key", filepath.Base(path))
			}
		}
		return nil
	})
	if data, _ := os.ReadFile(m.historyPath()); strings.Contains(string(data), key) || seen < 3 {
		t.Errorf("earlier messages hold the key, or nothing was saved (%d files)", seen)
	}
	if got := maskSecrets("aws_secret_access_key = wJaFaKe0FaKe1FaKe2FaKe3FaKe4FaKe5FaKe6Fa1"); strings.Contains(got, "wJaFaKe0") {
		t.Errorf("an imported chat keeps a key: %q", got)
	}
}

// A key in the finished files fails the final proof, and only the owner can
// let one stay, trusted included.
func TestAKeyInTheBuildFailsTheProof(t *testing.T) {
	ownSettings(t)
	m := serverModel(t)
	for rel, text := range map[string]string{".env": "STRIPE_SECRET_KEY=sk_live_FaKe0FaKe1FaKe2FaKe3\n", "dist/main.js": "k='sk_live_FaKe0FaKe1FaKe2FaKe3'\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(m.project.Root, rel)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.project.Root, rel), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	asked := false
	m.project.ApproveCommand = m.approver(func(_ context.Context, action, detail string) (bool, error) {
		asked = action == strayKeyAction && strings.Contains(detail, "dist/main.js: STRIPE_SECRET_KEY")
		return true, nil
	}, func(string, string) {})
	m.permissionMode = "trusted"
	if got := m.strayKeys(t.Context()); len(got) != 1 || asked {
		t.Fatalf("first time: %q, asked %t", got, asked)
	}
	if got := m.strayKeys(t.Context()); len(got) != 0 || !asked {
		t.Fatalf("the owner's yes: %q, asked %t", got, asked)
	}
	asked = false
	if got := m.strayKeys(t.Context()); len(got) != 0 || asked {
		t.Fatalf("asked again after the yes: %q, asked %t", got, asked)
	}
	if kept, _ := os.ReadFile(filepath.Join(m.stateDir, "keys-left")); strings.Contains(string(kept), "sk_live") {
		t.Error("what is kept holds the key itself")
	}
}
