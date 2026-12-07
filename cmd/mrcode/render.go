package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/x/ansi"
)

var (
	mdMu    sync.Mutex
	mdWidth int
	mdRend  *glamour.TermRenderer
)

func termRenderer(width int) *glamour.TermRenderer {
	mdMu.Lock()
	defer mdMu.Unlock()
	if mdRend == nil || mdWidth != width {
		r, err := glamour.NewTermRenderer(
			glamour.WithStandardStyle("dark"),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
		)
		if err != nil {
			return nil
		}
		mdRend, mdWidth = r, width
	}
	return mdRend
}

func renderMarkdown(body string, width int) string {
	r := termRenderer(width)
	if r == nil {
		return body
	}
	out, err := r.Render(body)
	if err != nil {
		return body
	}
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, ln := range lines {
		if visible := strings.TrimRight(ansi.Strip(ln), " "); visible != "" {
			lines[i] = ansi.Truncate(ln, ansi.StringWidth(visible), "")
		} else {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// flushTranscript keeps memory flat in very long sessions. Normal sessions
// (up to 3000 blocks) never flush, so scrollback is never lost in practice;
// beyond that, the oldest blocks are archived to disk to bound memory.
func (m *model) flushTranscript() {
	const keep, drop = 3000, 1500
	if len(m.blocks) <= keep {
		return
	}
	dir := filepath.Join(m.stateDir, "transcript")
	os.MkdirAll(dir, 0700)
	name := fmt.Sprintf("block-%d.txt", m.blocks[0].at.UnixNano())
	var out strings.Builder
	for _, b := range m.blocks[:drop] {
		fmt.Fprintf(&out, "[%s] %s: %s\n", b.kind, ansi.Strip(b.title), ansi.Strip(b.body))
	}
	os.WriteFile(filepath.Join(dir, name), []byte(out.String()), 0600)
	m.blocks = m.blocks[drop:]
	m.refreshTranscript()
}
