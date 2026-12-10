package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPasteFoldsAndReopens covers 5.2: a long paste folds to one row, and the
// text can be opened again, so nothing the owner pasted is lost.
func TestPasteFoldsAndReopens(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	long := strings.Repeat("line of pasted text\n", 20)

	folded := m.foldPaste(long)
	if strings.Contains(folded, "line of pasted text") {
		t.Fatalf("a long paste was not folded: %q", folded)
	}
	if !strings.Contains(folded, "20 lines") || !strings.Contains(folded, "/open 0") {
		t.Fatalf("folded row does not name its size and how to open it: %q", folded)
	}
	opened := m.openPaste(0)
	if opened != long {
		t.Fatal("the folded paste could not be opened again")
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "pastes")); err != nil {
		t.Fatal("the paste was not kept on disk")
	}
}

// TestShortPasteIsUntouched covers the other side: a short paste is not folded.
func TestShortPasteIsUntouched(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	short := "one line\nsecond line"
	if got := m.foldPaste(short); got != short {
		t.Fatalf("a short paste was folded: %q", got)
	}
}

// TestEditorRoundTrip covers Ctrl+G: the draft goes to the editor and comes back
// as the owner left it.
func TestEditorRoundTrip(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.input.SetValue("start of a long instruction")
	// A stand-in editor that appends a line, so the round trip is real.
	t.Setenv("EDITOR", "sh -c 'printf \"\\nadded in the editor\" >> \"$0\"'")
	text, err := m.openInEditor()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "start of a long instruction") || !strings.Contains(text, "added in the editor") {
		t.Fatalf("editor round trip lost the draft: %q", text)
	}
}
