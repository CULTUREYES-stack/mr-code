package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	mdMu    sync.Mutex
	mdWidth int
	mdRend  *glamour.TermRenderer
)

func mdStr(s string) *string { return &s }
func mdBool(b bool) *bool    { return &b }
func mdUint(u uint) *uint    { return &u }

// macStyles themes glamour with the app palette. Body text is deliberately
// left on the terminal's default foreground so it is readable on light and
// dark backgrounds; the palette shows in headings, code, lists and links.
func macStyles() gansi.StyleConfig {
	s := styles.DarkStyleConfig
	accent, fn := string(colAccent), string(colAssistant)
	str, num, danger, dim := "#57A773", "#C8933E", "#E05561", "#7A828E"

	s.Document.Margin = mdUint(1)
	s.Document.Color = nil
	s.Text = gansi.StylePrimitive{}
	s.Heading.Color, s.Heading.Bold = mdStr(accent), mdBool(true)
	for _, h := range []*gansi.StyleBlock{&s.H1, &s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		h.Color, h.Bold = mdStr(accent), mdBool(true)
		h.BackgroundColor, h.Suffix = nil, ""
		h.Prefix = "▍ "
	}
	s.Strong = gansi.StylePrimitive{Bold: mdBool(true)}
	s.Emph = gansi.StylePrimitive{Italic: mdBool(true)}
	s.Code.Color, s.Code.BackgroundColor = mdStr(str), nil
	s.Code.Prefix, s.Code.Suffix = "", ""
	s.CodeBlock.Color = nil
	s.CodeBlock.Margin, s.CodeBlock.Indent = mdUint(1), mdUint(1)
	s.Link.Color, s.Link.Underline = mdStr(accent), mdBool(true)
	s.LinkText.Color = mdStr(accent)
	s.Item.Color = mdStr(accent)
	s.Enumeration.Color = mdStr(accent)
	s.HorizontalRule.Color = mdStr(dim)
	s.BlockQuote.Color = mdStr(dim)
	s.CodeBlock.Chroma = &gansi.Chroma{
		Error:               gansi.StylePrimitive{Color: mdStr(danger)},
		Comment:             gansi.StylePrimitive{Color: mdStr(dim), Italic: mdBool(true)},
		CommentPreproc:      gansi.StylePrimitive{Color: mdStr(num)},
		Keyword:             gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordReserved:     gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordNamespace:    gansi.StylePrimitive{Color: mdStr(fn)},
		KeywordType:         gansi.StylePrimitive{Color: mdStr(fn)},
		Operator:            gansi.StylePrimitive{Color: mdStr(dim)},
		Punctuation:         gansi.StylePrimitive{Color: mdStr(dim)},
		NameBuiltin:         gansi.StylePrimitive{Color: mdStr(num)},
		NameTag:             gansi.StylePrimitive{Color: mdStr(danger)},
		NameAttribute:       gansi.StylePrimitive{Color: mdStr(num)},
		NameClass:           gansi.StylePrimitive{Bold: mdBool(true)},
		NameConstant:        gansi.StylePrimitive{Color: mdStr(num)},
		NameDecorator:       gansi.StylePrimitive{Color: mdStr(str)},
		NameException:       gansi.StylePrimitive{Color: mdStr(danger)},
		NameFunction:        gansi.StylePrimitive{Color: mdStr(fn)},
		Literal:             gansi.StylePrimitive{Color: mdStr(str)},
		LiteralNumber:       gansi.StylePrimitive{Color: mdStr(num)},
		LiteralDate:         gansi.StylePrimitive{Color: mdStr(num)},
		LiteralString:       gansi.StylePrimitive{Color: mdStr(str)},
		LiteralStringEscape: gansi.StylePrimitive{Color: mdStr(danger)},
		GenericDeleted:      gansi.StylePrimitive{Color: mdStr(danger)},
		GenericEmph:         gansi.StylePrimitive{Italic: mdBool(true)},
		GenericInserted:     gansi.StylePrimitive{Color: mdStr(str)},
		GenericStrong:       gansi.StylePrimitive{Bold: mdBool(true)},
		GenericSubheading:   gansi.StylePrimitive{Color: mdStr(accent)},
	}
	return s
}

func termRenderer(width int) *glamour.TermRenderer {
	mdMu.Lock()
	defer mdMu.Unlock()
	if mdRend == nil || mdWidth != width {
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(macStyles()),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
			glamour.WithColorProfile(lipgloss.ColorProfile()),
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
		ln = ansi.Truncate(ln, width, "…")
		if visible := strings.TrimRight(ansi.Strip(ln), " "); visible == "" {
			lines[i] = ""
		} else {
			lines[i] = ansi.Truncate(ln, ansi.StringWidth(visible), "")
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
