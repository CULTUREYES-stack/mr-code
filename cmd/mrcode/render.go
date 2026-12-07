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

var (
	inlineCodeRe = regexp.MustCompile("`([^`]+)`")
	boldRe       = regexp.MustCompile(`\*\*([^*]+)\*\*`)
)

func styleInline(s string) string {
	s = boldRe.ReplaceAllStringFunc(s, func(m string) string {
		return strongStyle.Render(strings.Trim(m, "*"))
	})
	return inlineCodeRe.ReplaceAllStringFunc(s, func(m string) string {
		return codeStyle.Render(strings.Trim(m, "`"))
	})
}

// renderMarkdown turns an assistant reply into distinct, coloured blocks:
// code fences get a bordered, syntax-highlighted box, headings and lists get
// their own styling, inline code is tinted, and prose is wrapped to width.
func renderMarkdown(body string, width int) string {
	if width < 8 {
		width = 8
	}
	var out []string
	lines := strings.Split(body, "\n")
	inCode, lang := false, ""
	var code []string
	flush := func() {
		name := lang
		if name == "" {
			name = "code"
		}
		out = append(out, borderStyle.Render("  ╭─ "+name))
		ext := "." + name
		switch name {
		case "python":
			ext = ".py"
		case "js", "javascript", "tsx", "jsx":
			ext = ".ts"
		case "golang":
			ext = ".go"
		case "bash":
			ext = ".sh"
		case "rust":
			ext = ".rs"
		}
		for _, cl := range code {
			hl := highlightCode(cl, ext)
			if name == "code" {
				hl = codeStyle.Render(cl)
			}
			out = append(out, ansi.Truncate(borderStyle.Render("  │ ")+hl, width, "…"))
		}
		out = append(out, borderStyle.Render("  ╰─"))
		code, lang = nil, ""
	}
	for _, raw := range lines {
		trim := strings.TrimSpace(raw)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			if inCode {
				flush()
				inCode = false
			} else {
				inCode = true
				lang = strings.TrimSpace(trim[3:])
			}
			continue
		}
		if inCode {
			code = append(code, raw)
			continue
		}
		switch {
		case trim == "":
			out = append(out, "")
		case strings.HasPrefix(trim, "#"):
			out = append(out, strings.Split(wrapANSI("  "+accentBold.Render(strings.TrimSpace(strings.TrimLeft(trim, "#"))), width), "\n")...)
		case strings.HasPrefix(trim, "> "):
			out = append(out, strings.Split(wrapANSI(borderStyle.Render("  │ ")+dimStyle.Render(strings.TrimSpace(trim[2:])), width), "\n")...)
		case isListItem(trim):
			wrapList("•", styleInline(strings.TrimSpace(trim[1:])), width, &out)
		case isNumbered(trim):
			n, rest, _ := numberedItem(trim)
			wrapList(n, styleInline(strings.TrimSpace(rest)), width, &out)
		case strings.HasPrefix(trim, "---") || strings.HasPrefix(trim, "***"):
			out = append(out, borderStyle.Render("  "+strings.Repeat("─", min(width-4, 40))))
		default:
			out = append(out, strings.Split(wrapANSI("  "+styleInline(trim), width), "\n")...)
		}
	}
	if inCode {
		flush()
	}
	return strings.Join(out, "\n")
}

func isListItem(s string) bool {
	if len(s) < 2 {
		return false
	}
	return (s[0] == '-' || s[0] == '*' || s[0] == '+') && s[1] == ' '
}

func isNumbered(s string) bool {
	_, _, ok := numberedItem(s)
	return ok
}

func numberedItem(s string) (bullet, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return s[:i+1], s[i+2:], true
	}
	return "", "", false
}

func wrapList(bullet, text string, width int, out *[]string) {
	marker := "  " + accentStyle.Render(bullet) + " "
	pad := strings.Repeat(" ", 2+len([]rune(bullet))+1)
	wrapped := strings.Split(wrapANSI(text, width-2-len([]rune(bullet))-1), "\n")
	for i, l := range wrapped {
		if i == 0 {
			*out = append(*out, marker+l)
		} else {
			*out = append(*out, pad+l)
		}
	}
}
