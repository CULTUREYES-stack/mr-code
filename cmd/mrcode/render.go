package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

var (
	pyKW = regexp.MustCompile(`\b(def|class|import|from|return|if|else|elif|for|while|try|except|raise|with|as|pass|yield|lambda|and|or|not|in|is|None|True|False|self)\b`)
	tsKW = regexp.MustCompile(`\b(function|const|let|var|return|if|else|for|while|class|interface|type|export|import|from|async|await|new|this|true|false|null|undefined)\b`)
	rsKW = regexp.MustCompile(`\b(fn|let|mut|struct|enum|impl|trait|pub|use|mod|return|if|else|for|while|loop|match|async|await|self|Self|true|false|None|Some|Ok|Err)\b`)
	shKW = regexp.MustCompile(`\b(echo|cd|ls|rm|mv|cp|mkdir|cat|grep|find|export|source|exit|if|then|else|elif|fi|for|do|done|while|case|esac)\b`)
)

func detectLang(s string) string {
	switch {
	case strings.Contains(s, "def ") || strings.Contains(s, "import ") && strings.Contains(s, ":"):
		return ".py"
	case strings.Contains(s, "func ") || strings.Contains(s, "package main"):
		return ".go"
	case strings.Contains(s, "const ") || strings.Contains(s, "function ") || strings.Contains(s, "=>"):
		return ".ts"
	case strings.Contains(s, "fn ") || strings.Contains(s, "let mut "):
		return ".rs"
	case strings.Contains(s, "#!/bin/") || strings.Contains(s, "echo ") || strings.Contains(s, "$("):
		return ".sh"
	default:
		return ".go"
	}
}

func highlightCode(s string, ext string) string {
	switch ext {
	case ".py", ".pyi":
		s = goStr.ReplaceAllStringFunc(s, func(m string) string { return stringStyle.Render(m) })
		s = pyKW.ReplaceAllStringFunc(s, func(m string) string { return keywordStyle.Render(m) })
	case ".ts", ".tsx", ".js", ".jsx":
		s = goStr.ReplaceAllStringFunc(s, func(m string) string { return stringStyle.Render(m) })
		s = tsKW.ReplaceAllStringFunc(s, func(m string) string { return keywordStyle.Render(m) })
	case ".rs":
		s = goStr.ReplaceAllStringFunc(s, func(m string) string { return stringStyle.Render(m) })
		s = rsKW.ReplaceAllStringFunc(s, func(m string) string { return keywordStyle.Render(m) })
	case ".sh":
		s = shKW.ReplaceAllStringFunc(s, func(m string) string { return keywordStyle.Render(m) })
	default:
		s = highlightGo(s)
	}
	return s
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
