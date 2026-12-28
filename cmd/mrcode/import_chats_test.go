package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLines(t *testing.T, path string, lines ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, line := range lines {
		data, _ := json.Marshal(line)
		b.Write(append(data, '\n'))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Chats Claude Code, Codex and OpenCode kept for this folder come in whole:
// what was said, each tool named, no thinking, no side agents, no injected
// blocks, keys hidden; importing again adds nothing; the model reads them.
func TestChatsFromOtherAgentsComeInWhole(t *testing.T) {
	home, root, other := t.TempDir(), t.TempDir(), t.TempDir()
	key := "sk-" + strings.Repeat("a1", 12)
	writeLines(t, filepath.Join(home, ".claude", "projects", "-p", "c1.jsonl"),
		map[string]any{"type": "user", "cwd": root, "message": map[string]any{"role": "user", "content": "Build the days app, my key is " + key}},
		map[string]any{"type": "assistant", "cwd": root, "message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "thinking", "thinking": "secret thoughts"},
			map[string]any{"type": "text", "text": "I will build it."},
			map[string]any{"type": "tool_use", "name": "Write"},
		}}},
		map[string]any{"type": "assistant", "cwd": root, "isSidechain": true, "message": map[string]any{"role": "assistant", "content": "a helper spoke"}},
		map[string]any{"type": "ai-title", "aiTitle": "Days app"},
	)
	writeLines(t, filepath.Join(home, ".claude", "projects", "-q", "c2.jsonl"),
		map[string]any{"type": "user", "cwd": other, "message": map[string]any{"role": "user", "content": "elsewhere"}})
	writeLines(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "18", "rollout-x.jsonl"),
		map[string]any{"type": "session_meta", "payload": map[string]any{"id": "cx1", "cwd": root}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "<environment_context>\n  <cwd>x</cwd>\n</environment_context>"}}}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Add Arabic"}}}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "reasoning", "summary": []any{}}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call", "name": "shell"}},
		map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "Arabic is added."}}}},
	)
	dbPath := openCodeDB(home)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE session (id text, parent_id text, title text, directory text, time_updated integer)",
		"CREATE TABLE message (id text, session_id text, time_created integer, data text)",
		"CREATE TABLE part (id text, message_id text, session_id text, data text)",
		"INSERT INTO session VALUES ('oc1', NULL, 'Fix the menu', '" + root + "', 1766000000000)",
		"INSERT INTO session VALUES ('oc2', 'oc1', 'a helper', '" + root + "', 1766000000000)",
		`INSERT INTO message VALUES ('m1', 'oc1', 1, '{"role":"user"}'), ('m2', 'oc1', 2, '{"role":"assistant"}')`,
		`INSERT INTO part VALUES ('p1', 'm1', 'oc1', '{"type":"text","text":"The menu is broken"}'), ('p2', 'm2', 'oc1', '{"type":"reasoning","text":"hmm"}'), ('p3', 'm2', 'oc1', '{"type":"tool","tool":"edit"}'), ('p4', 'm2', 'oc1', '{"type":"text","text":"Fixed it."}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	found := findForeignChats(root, home)
	if len(found) != 3 {
		t.Fatalf("found %d chats, want 3 for this folder only: %+v", len(found), found)
	}
	m := testModel()
	m.root, m.stateDir = root, t.TempDir()
	want := map[string][]string{
		"Claude Code": {"Build the days app", "I will build it.\n\n→ Write", "Days app"},
		"Codex":       {"Add Arabic", "→ shell\n\nArabic is added."},
		"OpenCode":    {"The menu is broken", "→ edit\n\nFixed it.", "Fix the menu"},
	}
	for _, c := range found {
		if _, err := m.importChat(c, home); err != nil {
			t.Fatalf("%s: %v", c.Agent, err)
		}
		data, _ := os.ReadFile(importedFile(m.stateDir, c))
		kept := string(data)
		for _, w := range want[c.Agent] {
			if !strings.Contains(kept, strings.ReplaceAll(w, "\n", `\n`)) {
				t.Errorf("%s: missing %q in %s", c.Agent, w, kept)
			}
		}
		for _, never := range []string{"secret thoughts", "a helper spoke", "environment_context", key, "hmm", "elsewhere"} {
			if strings.Contains(kept, never) {
				t.Errorf("%s kept %q", c.Agent, never)
			}
		}
	}
	for _, c := range found {
		if _, err := m.importChat(c, home); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(importedChats(m.stateDir)); n != 3 {
		t.Fatalf("importing again left %d chats, want 3", n)
	}
	if sessions, _ := m.savedSessions(); len(sessions) != 0 {
		t.Fatal("imported chats were mixed into the owner's own chats")
	}
	read := importedChatTool(m.stateDir)
	list := callTool(t, read, map[string]string{})
	if !strings.Contains(list.Content, "codex-cx1") || !strings.Contains(list.Content, "Fix the menu") {
		t.Fatalf("list: %s", list.Content)
	}
	raw, _ := json.Marshal(map[string]any{"id": "codex-cx1", "from": 1})
	page, _ := read.Call(context.Background(), raw)
	if !strings.Contains(page.Content, "Person:\nAdd Arabic") || !strings.Contains(page.Content, "end of the chat") || strings.Contains(page.Content, "Imported from") {
		t.Fatalf("page: %s", page.Content)
	}
}

// A chat exported to a file, or a folder of them, comes in whole, in parts,
// keys hidden; the guide says how to export from each agent.
func TestAnExportedChatComesIn(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	dir := filepath.Join(m.root, "hermes-chats")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key := "nvapi-" + strings.Repeat("b2", 12)
	long := strings.Repeat("a line of the chat\n", 4000)
	for name, text := range map[string]string{"one.md": "# Plan talk\nUse my key " + key + "\n" + long + "the last line", "skip.png": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	said := m.importExported("hermes-chats")
	if !strings.Contains(said, "Imported 1 exported chat") || !strings.Contains(said, "one.md") {
		t.Fatalf("said: %s", said)
	}
	read := importedChatTool(m.stateDir)
	var all strings.Builder
	for from := 0; ; {
		raw, _ := json.Marshal(map[string]any{"id": "file-one", "from": from})
		page, _ := read.Call(context.Background(), raw)
		all.WriteString(page.Content)
		if strings.Contains(page.Content, "end of the chat") || page.IsError {
			break
		}
		from++
	}
	got := all.String()
	if !strings.Contains(got, "# Plan talk") || !strings.Contains(got, "the last line") || strings.Contains(got, key) {
		t.Fatalf("the file did not come in whole, or its key showed")
	}
	if !strings.Contains(m.importExported("nowhere"), "hermes sessions export") {
		t.Fatal("no guide when the file is missing")
	}
}

// /import always says what it found about chats, and words in angle brackets
// stay on the screen.
func TestImportSaysWhatItFoundAboutChats(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.width, m.height = 120, 40
	useHome(t.Setenv, t.TempDir())
	m.handleHandoffImport("import", "/import")
	shown := ansi.Strip(m.transcript)
	for _, want := range []string{"Chats from other agents", "/import chats <file>", "/import <file> opens"} {
		if !strings.Contains(strings.Join(strings.Fields(shown), " "), want) {
			t.Errorf("missing %q in:\n%s", want, shown)
		}
	}
}

// Files whose names differ only in marks stay two chats, the words in them
// are found, and a path is read as it was typed.
func TestExportedFilesStayApartAndAreFound(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	for name, text := range map[string]string{"a b.txt": "the blue kite", "a_b.txt": "the red kite", "a'b.txt": "the old kite"} {
		if err := os.WriteFile(filepath.Join(m.root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if said := m.importExported(`"` + name + `"`); !strings.Contains(said, "Imported 1") {
			t.Fatal(said)
		}
	}
	found := searchSavedSessions(t.Context(), importedDir(m.stateDir), "", "kite")
	for _, want := range []string{"blue kite", "red kite", "old kite"} {
		if !strings.Contains(found, want) {
			t.Errorf("not found: %s in %s", want, found)
		}
	}
	if _, err := m.importHandoff("a_b.txt"); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("a path from the project was not opened: %v", err)
	}
}

// Two folders are the same one or not as the disk has them, whatever their
// letters.
func TestSameFolderAsksTheDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Shop")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(dir), "shop")
	apart := os.Mkdir(other, 0o700) == nil
	if sameFolder(dir, other) == apart || !sameFolder(dir, dir+"/") {
		t.Fatalf("apart %t", apart)
	}
}
