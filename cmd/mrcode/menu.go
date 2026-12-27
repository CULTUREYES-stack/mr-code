package main

import (
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A menu is the one list every command with choices opens, the way the model
// list works: arrows move, typing narrows the list, Enter picks, Esc goes
// back. Nobody has to remember a command's words or spacing.
type menu struct {
	title string
	items []menuItem
	// all holds the rows behind the groups; typing searches them too.
	all   []menuItem
	index int
	// filter is what the owner typed to narrow the list.
	filter string
	// number, when set, turns a typed number into an item: "Use 750".
	number func(m *model, n int) tea.Cmd
	// back opens the list this one came from; nil closes.
	back func(m *model)
	// other takes what the owner typed when no row is it: "Add …".
	other func(m *model, text string) tea.Cmd
	// otherIs says what such a typed answer is, where it is not a command;
	// it is offered only when no row matches.
	otherIs string
}

type menuItem struct {
	label, detail string
	// group is the heading the row stands under; state is what it is now:
	// connected, installed or available, each with its own color and mark.
	group, state string
	current      bool
	pick         func(m *model) tea.Cmd
}

func (m *model) openMenu(title string, items []menuItem) *menu {
	m.menu = &menu{title: title, items: items}
	for i, item := range items {
		if item.current {
			m.menu.index = i
		}
	}
	m.input.Blur()
	return m.menu
}

func (m *model) closeMenu() tea.Cmd {
	m.menu = nil
	return m.input.Focus()
}

// shown is the list as it stands after the owner's typing.
func (u *menu) shown() []menuItem {
	// Rows whose name holds every typed word come first, then rows where
	// only the description does.
	var out, byDetail []menuItem
	words := strings.Fields(strings.ToLower(u.filter))
	rows := u.items
	if len(words) > 0 && u.all != nil {
		rows = append(slices.Clone(u.items), u.all...)
	}
	for _, item := range rows {
		label, text := strings.ToLower(item.label), strings.ToLower(item.label+" "+item.detail)
		inLabel, match := true, true
		for _, w := range words {
			inLabel = inLabel && strings.Contains(label, w)
			match = match && strings.Contains(text, w)
		}
		switch {
		case inLabel:
			out = append(out, item)
		case match:
			byDetail = append(byDetail, item)
		}
	}
	out = append(out, byDetail...)
	if typed := strings.TrimSpace(u.filter); typed != "" && u.other != nil && (u.otherIs == "" || len(out) == 0) && !slices.ContainsFunc(out, func(item menuItem) bool { return item.label == typed }) {
		other := u.other
		label, detail := "Add "+typed, "a command not in the list"
		if u.otherIs != "" {
			label, detail = "Use "+typed, u.otherIs
		}
		out = append(out, menuItem{label: label, detail: detail, pick: func(m *model) tea.Cmd { return other(m, typed) }})
	}
	if n, err := strconv.Atoi(strings.TrimSpace(u.filter)); err == nil && u.number != nil {
		number := u.number
		out = append(out, menuItem{label: "Use " + strconv.Itoa(n), pick: func(m *model) tea.Cmd { return number(m, n) }})
	}
	return out
}

func (m *model) updateMenu(key tea.KeyMsg) tea.Cmd {
	u := m.menu
	items := u.shown()
	page := max(1, m.height/2-4)
	switch key.String() {
	case "up", "shift+tab":
		u.index = max(0, u.index-1)
	case "down", "tab":
		u.index = min(len(items)-1, u.index+1)
	case "pgup":
		u.index = max(0, u.index-page)
	case "pgdown":
		u.index = min(len(items)-1, u.index+page)
	case "home":
		u.index = 0
	case "end":
		u.index = len(items) - 1
	case "esc", "ctrl+c":
		if u.filter != "" {
			u.filter, u.index = "", 0
			return nil
		}
		if u.back != nil {
			u.back(m)
			return nil
		}
		return m.closeMenu()
	case "backspace":
		if u.filter != "" {
			u.filter = string([]rune(u.filter)[:len([]rune(u.filter))-1])
			u.index = 0
		}
	case "enter":
		if len(items) == 0 {
			return nil
		}
		item := items[min(u.index, len(items)-1)]
		if item.pick == nil {
			return nil
		}
		before := m.menu
		m.menu = nil
		cmd := item.pick(m)
		if m.menu == nil {
			return tea.Batch(cmd, m.input.Focus())
		}
		if m.menu != before && m.menu.back == nil {
			// A list opened from a list goes back to it.
			m.menu.back = func(m *model) { m.menu = before }
		}
		return cmd
	default:
		// "/" with nothing typed leaves the list for a command, as the
		// prompt would take it.
		if key.Type == tea.KeyRunes && u.filter == "" && strings.HasPrefix(string(key.Runes), "/") {
			cmd := m.closeMenu()
			m.input.SetValue(string(key.Runes))
			m.input.CursorEnd()
			m.updateCommandPicker()
			return cmd
		}
		if key.Type == tea.KeyRunes || key.Type == tea.KeySpace {
			typed := string(key.Runes)
			if key.Type == tea.KeySpace {
				typed = " "
			}
			u.filter += typed
			u.index = 0
			// In a short list of answers, typing that is not an answer is
			// the owner writing a message: it goes to the prompt, never lost.
			if len(u.items) <= 4 && u.number == nil && len(u.shown()) == 0 {
				text := u.filter
				cmd := m.closeMenu()
				m.input.SetValue(text)
				m.input.CursorEnd()
				return cmd
			}
		}
	}
	return nil
}

func (m *model) menuView(width int) string {
	u := m.menu
	items := u.shown()
	room := max(3, m.height/2-4)
	start := min(max(0, u.index-room/2), max(0, len(items)-room))
	// Group names take rows too: the marked one always stays in sight.
	for ; start < u.index; start++ {
		rows, group := 0, ""
		for _, item := range items[start : u.index+1] {
			if rows++; item.group != group {
				if group = item.group; group != "" {
					rows++
				}
			}
		}
		if rows <= room {
			break
		}
	}
	head := accentBold.Render(u.title)
	if u.filter != "" {
		head += dimStyle.Render("  · " + u.filter)
	}
	lines := []string{head}
	group := ""
	for i := start; i < len(items) && len(lines) <= room; i++ {
		item := items[i]
		if item.group != group {
			if group = item.group; group != "" {
				if len(lines) >= room && i > u.index {
					break
				}
				lines = append(lines, accentStyle.Render(group))
			}
		}
		label := item.label
		if item.current {
			label += "  ✓"
		}
		text := label
		if item.detail != "" {
			text += dimStyle.Render("  " + item.detail)
		}
		marker := "  "
		if i == u.index {
			marker = accentStyle.Render("❯ ")
			text = accentBold.Render(label) + dimStyle.Render("  "+item.detail)
			if item.detail == "" {
				text = accentBold.Render(label)
			}
		}
		lines = append(lines, ansi.Truncate(marker+stateMark(item.state)+text, max(1, width-2), "…"))
	}
	if len(items) == 0 {
		lines = append(lines, dimStyle.Render("  Nothing matches; Esc clears what you typed."))
	}
	help := "↑↓ choose · Enter picks · type to narrow · Esc back"
	if u.number != nil {
		help = "↑↓ choose · Enter picks · type a number for your own value · Esc back"
	}
	lines = append(lines, dimStyle.Render(help))
	return screenBox(strings.Join(lines, "\n"), width+4, colAccent)
}

// stateMark shows what a row is now, in a shape and a color, so neither is
// needed to understand the other.
func stateMark(state string) string {
	switch state {
	case "connected":
		return successStyle.Render("● ")
	case "installed", "imported":
		return toolStyle.Render("◆ ")
	case "available", "off":
		return dimStyle.Render("○ ")
	case "on":
		return successStyle.Render("● ")
	}
	return ""
}
