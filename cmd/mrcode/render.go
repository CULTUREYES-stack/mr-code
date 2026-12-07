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

func macStyles() gansi.StyleConfig {
	s := styles.DarkStyleConfig
	accent, assistant := string(colAccent), string(colAssistant)
	green, amber := string(colUser), string(colTool)
	dim, faint, danger := string(colDim), string(colFaint), string(colError)
	text, bright := "#D7DAE0", "#E6ECFF"

	s.Document.Margin = mdUint(1)
	s.Document.Color = mdStr(text)
	s.Heading.Color, s.Heading.Bold = mdStr(accent), mdBool(true)
	for _, h := range []*gansi.StyleBlock{&s.H1, &s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		h.Color, h.Bold = mdStr(accent), mdBool(true)
		h.BackgroundColor, h.Suffix = nil, ""
		h.Prefix = "▍ "
	}
	s.Text.Color = mdStr(text)
	s.Strong.Color, s.Strong.Bold = mdStr(bright), mdBool(true)
	s.Emph.Italic = mdBool(true)
	s.Code.Color, s.Code.BackgroundColor = mdStr(green), nil
	s.Code.Prefix, s.Code.Suffix = "", ""
	s.CodeBlock.Margin, s.CodeBlock.Indent = mdUint(1), mdUint(1)
	s.CodeBlock.Color = mdStr(text)
	s.Link.Color, s.Link.Underline = mdStr(accent), mdBool(true)
	s.LinkText.Color = mdStr(accent)
	s.Item.Color = mdStr(accent)
	s.Enumeration.Color = mdStr(accent)
	s.HorizontalRule.Color = mdStr(faint)
	s.BlockQuote.Color = mdStr(dim)
	s.CodeBlock.Chroma = &gansi.Chroma{
		Text:                gansi.StylePrimitive{Color: mdStr(text)},
		Error:               gansi.StylePrimitive{Color: mdStr(danger)},
		Comment:             gansi.StylePrimitive{Color: mdStr(dim), Italic: mdBool(true)},
		CommentPreproc:      gansi.StylePrimitive{Color: mdStr(amber)},
		Keyword:             gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordReserved:     gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordNamespace:    gansi.StylePrimitive{Color: mdStr(assistant)},
		KeywordType:         gansi.StylePrimitive{Color: mdStr(assistant)},
		Operator:            gansi.StylePrimitive{Color: mdStr(dim)},
		Punctuation:         gansi.StylePrimitive{Color: mdStr(dim)},
		Name:                gansi.StylePrimitive{Color: mdStr(text)},
		NameBuiltin:         gansi.StylePrimitive{Color: mdStr(amber)},
		NameTag:             gansi.StylePrimitive{Color: mdStr(danger)},
		NameAttribute:       gansi.StylePrimitive{Color: mdStr(amber)},
		NameClass:           gansi.StylePrimitive{Color: mdStr(bright), Bold: mdBool(true)},
		NameConstant:        gansi.StylePrimitive{Color: mdStr(amber)},
		NameDecorator:       gansi.StylePrimitive{Color: mdStr(green)},
		NameException:       gansi.StylePrimitive{Color: mdStr(danger)},
		NameFunction:        gansi.StylePrimitive{Color: mdStr(assistant)},
		NameOther:           gansi.StylePrimitive{Color: mdStr(text)},
		Literal:             gansi.StylePrimitive{Color: mdStr(green)},
		LiteralNumber:       gansi.StylePrimitive{Color: mdStr(amber)},
		LiteralDate:         gansi.StylePrimitive{Color: mdStr(amber)},
		LiteralString:       gansi.StylePrimitive{Color: mdStr(green)},
		LiteralStringEscape: gansi.StylePrimitive{Color: mdStr(danger)},
		GenericDeleted:      gansi.StylePrimitive{Color: mdStr(danger)},
		GenericEmph:         gansi.StylePrimitive{Italic: mdBool(true)},
		GenericInserted:     gansi.StylePrimitive{Color: mdStr(green)},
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
