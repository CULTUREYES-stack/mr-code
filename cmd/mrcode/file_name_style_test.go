package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// A file name in a reply keeps its color and is never bold.
func TestAFileNameIsColoredNotBold(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	mdMu.Lock()
	mdRend = nil
	mdMu.Unlock()
	t.Cleanup(func() {
		lipgloss.SetColorProfile(before)
		mdMu.Lock()
		mdRend = nil
		mdMu.Unlock()
	})
	for _, body := range []string{"See `cmd/app/main.go` now.", "- `cmd/app/main.go`: the start", "**`cmd/app/main.go`**", "### `cmd/app/main.go`"} {
		out := renderMarkdown(body, 80)
		t.Logf("%q", out)
		at := strings.Index(out, "cmd/app/main.go")
		if at < 0 {
			t.Fatalf("the name is missing: %q", out)
		}
		style := out[strings.LastIndex(out[:at], "\x1b["):at]
		if !strings.Contains(style, "38;") {
			t.Errorf("no color: %q", out)
		}
		if strings.HasSuffix(style, ";1m") || strings.Contains(style, ";1;") || strings.Contains(style, "[1;") {
			t.Errorf("bold: %q", out)
		}
	}
}
