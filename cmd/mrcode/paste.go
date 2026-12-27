package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// pasteFoldLines is how many lines a paste may have before it folds to one row
// (0 never folds). A long paste pushed into the box pushes the work off the
// screen, and the owner loses sight of both. The model always gets it whole.
var pasteFoldLines = 8

var foldedPasteRow = regexp.MustCompile(`\[pasted \d+ (?:lines|characters) · /open (\d+) to see it\]`)

// expandPastes puts each folded paste back in full, for the model.
func (m *model) expandPastes(text string) string {
	return foldedPasteRow.ReplaceAllStringFunc(text, func(row string) string {
		index, _ := strconv.Atoi(foldedPasteRow.FindStringSubmatch(row)[1])
		if index < 1 || index > len(m.foldedPastes) {
			return row
		}
		data, err := os.ReadFile(m.foldedPastes[index-1])
		if err != nil {
			m.addBlock("notice", "Paste not read", "The model did not get the pasted text: its file is gone. Paste it again.")
			return "[The owner pasted text here, and its file is gone: say so and ask for it again.]"
		}
		return string(data)
	})
}

// foldPaste turns a long paste into one row that names its size, keeping the
// text in a file the owner can reopen. Short pastes pass through untouched.
func (m *model) foldPaste(text string) string {
	// Terminals send a pasted line end as \r, \n or both.
	whole := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	// Count real lines, so the folded row tells the truth about the paste. A
	// long paragraph is few lines and still fills the box: count its rows too.
	lines := strings.Split(strings.TrimRight(whole, "\n"), "\n")
	rows, size := 0, fmt.Sprintf("%d lines", len(lines))
	for _, line := range lines {
		rows += 1 + max(0, ansi.StringWidth(line)-1)/max(1, m.input.Width())
	}
	if pasteFoldLines == 0 || rows < pasteFoldLines {
		return text
	}
	if len(lines) < pasteFoldLines {
		size = fmt.Sprintf("%d characters", utf8.RuneCountInString(whole))
	}
	dir := m.stateDir
	if dir == "" {
		return text
	}
	folder := dir + "/pastes"
	os.MkdirAll(folder, 0700)
	// A name of its own: other windows of the project keep pastes here too.
	file, err := os.CreateTemp(folder, "paste-*.txt")
	if err != nil {
		return text
	}
	_, err = file.WriteString(whole)
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return text
	}
	m.foldedPastes = append(m.foldedPastes, file.Name())
	return fmt.Sprintf("[pasted %s · /open %d to see it]", size, len(m.foldedPastes))
}

// openPaste shows a folded paste again, so nothing the owner pasted is lost.
func (m *model) openPaste(index int) string {
	if index < 0 || index >= len(m.foldedPastes) {
		return fmt.Sprintf("There are %d folded pastes. /open lists them.", len(m.foldedPastes))
	}
	data, err := os.ReadFile(m.foldedPastes[index])
	if err != nil {
		return "That paste is gone: " + err.Error()
	}
	return string(data)
}

// openInEditor hands the draft to the owner's own editor. Ctrl+G is the habit
// from every other terminal tool, and a long instruction is easier to write
// there than in a box three lines tall.
func (m *model) openInEditor() tea.Cmd {
	failed := func(err error) tea.Cmd { return func() tea.Msg { return editorDoneMsg{err: err} } }
	editor := firstEnv("VISUAL", "EDITOR")
	if editor == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad"
		}
	}
	file, err := os.CreateTemp("", "mrcode-draft-*.md")
	if err != nil {
		return failed(err)
	}
	path := file.Name()
	_, err = file.WriteString(m.input.Value())
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(path)
		return failed(err)
	}
	// The editor gets the terminal to itself until it closes.
	return runInTerminal(editorCommand(editor, path), func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorDoneMsg{err: fmt.Errorf("%s: %w", editor, err)}
		}
		data, err := os.ReadFile(path)
		return editorDoneMsg{text: string(data), err: err}
	})
}

// runInTerminal hands the terminal to another program; tests replace it.
var runInTerminal = tea.ExecProcess

// hidePastedKeys rewrites each folded paste in text without the keys an
// install line writes out, once they have been read.
func (m *model) hidePastedKeys(text string) {
	whole := m.expandPastes(text)
	secrets := installSecrets(whole)
	if len(secrets) == 0 {
		return
	}
	for _, match := range foldedPasteRow.FindAllStringSubmatch(text, -1) {
		index, _ := strconv.Atoi(match[1])
		if index < 1 || index > len(m.foldedPastes) {
			continue
		}
		if data, err := os.ReadFile(m.foldedPastes[index-1]); err == nil {
			hidden := string(data)
			for _, secret := range secrets {
				hidden = strings.ReplaceAll(hidden, secret, "[key]")
			}
			if err := os.WriteFile(m.foldedPastes[index-1], []byte(hidden), 0600); err != nil {
				m.addBlock("notice", "Pasted text", "The key is still in the kept copy of what you pasted: "+err.Error()+"\nDelete that file: "+m.foldedPastes[index-1])
			}
		}
	}
}
