package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The phone shows the same card the terminal shows beside the chat: a list
// (menus, the model picker), a step that takes typed words (connect), the
// side chat, the plan card, or a Status · Usage · State card. Its answer goes
// back through the same code as the terminal's keys.

// remoteRow is one row the phone can tap.
type remoteRow struct {
	Label   string `json:"label"`
	Detail  string `json:"detail,omitempty"`
	Group   string `json:"group,omitempty"`
	State   string `json:"state,omitempty"`
	Current bool   `json:"current,omitempty"`
}

// remoteField is a box the phone types into; Secret shows only dots.
type remoteField struct {
	Placeholder string `json:"placeholder"`
	Value       string `json:"value,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Send        string `json:"send"`
	// Live sends while typing, for a list that narrows as you type.
	Live bool `json:"live,omitempty"`
}

// remoteScreenMax is the most text a screen carries to the phone; a longer
// plan ends with a line saying the rest is in the terminal.
const remoteScreenMax = 256 << 10

func remoteScreenText(s string) string {
	if len(s) <= remoteScreenMax {
		return s
	}
	cut := remoteScreenMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n\n… (cut here: the rest is in the terminal)"
}

// remotePickerRows is how many models the phone lists at once; typing
// narrows the rest.
const remotePickerRows = 120

// remoteScreen is the card the terminal shows now beside the chat and the
// identity it keeps while it stays open; nil when there is none.
func (m *model) remoteScreen() (any, *remoteAsk) {
	ask := &remoteAsk{Type: "ask", Options: []remoteOption{}, Lasting: true}
	switch m.screenKind() {
	case "plan":
		card := m.specCard
		question, labels := m.planWords(*card)
		ask.Kind, ask.Title, ask.Question = "plan", card.ready(), question
		var text []string
		short, rest := shortFirst(card.Kind, string(card.blueprint))
		if why := strings.TrimSpace(card.Why + "\n" + card.Changes); why != "" {
			text = append(text, "**What changed, and why**\n\n"+why)
		}
		if card.Unread != "" {
			text = append(text, "**Not read by**\n\n"+card.Unread)
		}
		if short != "" {
			text = append(text, short)
		}
		if card.Apart != "" {
			text = append(text, "**Beside its study**\n\n"+card.Apart)
		}
		if card.KindLine != "" {
			text = append(text, "**"+card.KindLine+"**")
		}
		if card.Replaces != "" {
			text = append(text, "**Replaces the open plan:** "+card.Replaces)
		}
		if card.Straight != "" {
			text = append(text, "**No study of its own, no design:** Mr. Code goes straight to the plan: "+card.Straight)
		}
		if card.Size != "" {
			text = append(text, "**This change is "+card.Size+"**\n\n"+strings.ReplaceAll(card.SizeFacts, "\n", "\n\n"))
		}
		if how := m.cardAllotted(*card); len(how) > 0 {
			text = append(text, "**How it is worked on**\n\n"+strings.Join(how, "\n\n"))
		}
		if team := m.teamShown(); len(team) > 0 {
			text = append(text, "**The team**\n\n"+strings.Join(team, "\n\n"))
		}
		ask.Text = remoteScreenText(strings.Join(append(text, rest), "\n\n"))
		for i, choice := range m.planChoices() {
			ask.Rows = append(ask.Rows, remoteRow{Label: labels[choice], Current: i == min(m.specChoice, len(m.planChoices())-1)})
		}
		ask.Index = -1
		ask.Field = &remoteField{Placeholder: cardWordsAsk}
		return card, ask
	case "menu":
		u := m.menu
		ask.Kind, ask.Title = "menu", ansi.Strip(u.title)
		for _, item := range u.shown() {
			ask.Rows = append(ask.Rows, remoteRow{Label: ansi.Strip(item.label), Detail: ansi.Strip(item.detail), Group: ansi.Strip(item.group), State: item.state, Current: item.current})
		}
		ask.Index = u.index
		if u.other != nil || u.number != nil || len(u.items)+len(u.all) > 8 {
			ask.Field = &remoteField{Placeholder: "Type to search", Value: u.filter, Send: "Search", Live: true}
		}
		back := "Close"
		if u.back != nil {
			back = "Back"
		}
		ask.Options = []remoteOption{{Label: back, Value: "key:esc"}}
		return u, ask
	case "picker1":
		ask.Kind, ask.Title = "picker", "Choose a provider"
		for i, p := range pickerProviders {
			ask.Rows = append(ask.Rows, remoteRow{Label: p.label, Current: m.client != nil && i == m.activePickerProvider()})
		}
		ask.Index = m.modelPickerIndex
		ask.Options = []remoteOption{{Label: "Close", Value: "key:esc"}}
		return "picker" + strconv.Itoa(m.modelPickerStage), ask
	case "picker2":
		rows := m.pickerRows()
		ask.Kind, ask.Title = "picker", "Choose a model"
		if m.pickerAssignment != "" {
			ask.Title = "Choose a model for the " + roleName(m.pickerAssignment)
			if m.pickerAssignment == "/backup add" {
				ask.Title = "Choose a backup model"
			}
		}
		ask.Prompt = fmt.Sprintf("%d of %d", len(rows), len(m.pickerCatalog()))
		heads := familyHeads(rows)
		for i, item := range rows[:min(len(rows), remotePickerRows)] {
			label := item.Name
			if label == "" {
				label = item.DisplayName
			}
			if label == "" {
				label = item.ID
			}
			detail := m.pickerDetail(item)
			ask.Rows = append(ask.Rows, remoteRow{Label: ansi.Strip(label), Detail: strings.TrimSpace(item.ID + " · " + detail), Group: heads[i], Current: item.ID == m.modelName})
		}
		ask.Index = m.modelPickerIndex
		ask.Field = &remoteField{Placeholder: m.modelSearch.Placeholder, Value: m.modelSearch.Value(), Send: "Search", Live: true}
		ask.Options = []remoteOption{{Label: "Back", Value: "key:esc"}}
		if teamRole(m.pickerAssignment) {
			ask.Options = append(ask.Options, remoteOption{Label: "Another provider", Value: "key:tab"})
		}
		return "picker" + strconv.Itoa(m.modelPickerStage), ask
	case "connect":
		ask.Kind, ask.Title = "connect", "Connect a provider"
		ask.Prompt = m.connectLabel()
		secret := m.connectionInput.EchoMode == textinput.EchoPassword
		field := &remoteField{Placeholder: m.connectionInput.Placeholder, Secret: secret, Send: "Next"}
		if !secret {
			field.Value = m.connectionInput.Value()
		}
		ask.Field = field
		ask.Options = []remoteOption{{Label: "Cancel", Value: "key:esc"}}
		return "connect" + strconv.Itoa(m.connectionStep), ask
	case "side":
		ask.Kind, ask.Title = "side", "Side chat"
		var text []string
		for _, line := range m.side.said {
			said := strings.TrimSpace(line.text)
			if said == "" {
				said = "_reading…_"
			}
			text = append(text, "**"+line.who+"**\n\n"+said)
		}
		if len(text) == 0 {
			text = []string{"Ask anything about the work. It goes on beside this."}
		}
		ask.Text = remoteScreenText(strings.Join(text, "\n\n"))
		if m.side.running {
			ask.Prompt = "Answering · the work goes on"
		} else {
			ask.Field = &remoteField{Placeholder: "Ask beside the work", Send: "Ask"}
		}
		ask.Options = []remoteOption{{Label: "Send this to the work", Value: "key:ctrl+s"}, {Label: "Close", Value: "key:esc"}}
		return m.side, ask
	case "info":
		c := m.infoCard
		ask.Kind, ask.Title, ask.Text, ask.Mono = "info", ansi.Strip(c.title), remoteScreenText(ansi.Strip(c.body)), true
		ask.Table = m.remoteInfoRows(c.rows)
		if c.tabbed {
			for i, tab := range infoTabs {
				ask.Options = append(ask.Options, remoteOption{Label: tab, Value: "tab:" + strconv.Itoa(i)})
			}
			ask.Highlighted = "tab:" + strconv.Itoa(c.tab)
		}
		ask.Options = append(ask.Options, remoteOption{Label: "Close", Value: "key:esc"})
		// One card on the phone while its tabs change.
		return "info", ask
	}
	return nil, nil
}

// remoteRowNamed is where the row the phone showed at row, under label, is now;
// "" when it is gone or cannot be told from another.
func (m *model) remoteRowNamed(row, label string) string {
	_, ask := m.remoteScreen()
	if ask == nil {
		return ""
	}
	if n, err := strconv.Atoi(row); err == nil && n >= 0 && n < len(ask.Rows) && ask.Rows[n].Label == label {
		return row
	}
	found := ""
	for i, r := range ask.Rows {
		if r.Label == label {
			if found != "" {
				return ""
			}
			found = strconv.Itoa(i)
		}
	}
	return found
}

// remoteAnswerScreen applies the phone's answer to the open screen through
// the terminal's own keys: pick:N chooses row N, text:… is what was typed,
// key:… a key, tab:N a tab of the info card. words go with a plan's answer.
func (m *model) remoteAnswerScreen(value, words string) tea.Cmd {
	kind, arg, _ := strings.Cut(value, ":")
	if row, label, named := strings.Cut(arg, ":"); kind == "pick" && named {
		// The list may have moved since the phone drew it: the row tapped is
		// the one with that name, or none.
		if arg = m.remoteRowNamed(row, label); arg == "" {
			return nil
		}
	}
	press := func(k tea.KeyMsg) tea.Cmd {
		_, cmd := m.Update(k)
		return cmd
	}
	enter, esc := tea.KeyMsg{Type: tea.KeyEnter}, tea.KeyMsg{Type: tea.KeyEsc}
	keyOf := map[string]tea.KeyMsg{"enter": enter, "esc": esc, "tab": {Type: tea.KeyTab}, "ctrl+s": {Type: tea.KeyCtrlS}}
	switch m.screenKind() {
	case "plan":
		n, err := strconv.Atoi(arg)
		if kind != "pick" || err != nil || n < 0 || n >= len(m.planChoices()) {
			return nil
		}
		m.specChoice = n
		m.keepCardWords()
		cmd, _ := m.answerPlan(words)
		return cmd
	case "menu":
		switch kind {
		case "pick":
			n, err := strconv.Atoi(arg)
			if err != nil || n < 0 || n >= len(m.menu.shown()) {
				return nil
			}
			m.menu.index = n
			return m.updateMenu(enter)
		case "text":
			m.menu.filter, m.menu.index = arg, 0
			return nil
		case "key":
			return m.updateMenu(keyOf[arg])
		}
	case "picker1", "picker2":
		switch kind {
		case "pick":
			n, err := strconv.Atoi(arg)
			count := len(pickerProviders)
			if m.modelPickerStage >= 2 {
				count = len(m.pickerRows())
			}
			if err != nil || n < 0 || n >= count {
				return nil
			}
			m.modelPickerIndex = n
			return m.updateModelPicker(enter)
		case "text":
			if m.modelPickerStage >= 2 {
				m.modelSearch.SetValue(arg)
				m.modelPickerIndex = 0
			}
			return nil
		case "key":
			return m.updateModelPicker(keyOf[arg])
		}
	case "connect":
		switch kind {
		case "text":
			m.connectionInput.SetValue(strings.TrimSpace(arg))
			return press(enter)
		case "key":
			return press(esc)
		}
	case "side":
		switch kind {
		case "text":
			if strings.TrimSpace(arg) == "" {
				return nil
			}
			return m.askSide(strings.TrimSpace(arg))
		case "key":
			if cmd, taken := m.sideKey(arg); taken {
				return cmd
			}
		}
	case "info":
		switch kind {
		case "tab":
			if n, err := strconv.Atoi(arg); err == nil && m.infoCard.tabbed {
				m.openInfo(n)
			}
		case "key":
			m.infoCard = nil
		}
	}
	return nil
}

// screenKind names the card the terminal shows beside the chat, in the
// order the terminal draws them: an open plan card first, then what the
// owner opened (a list, the model picker, a connect step, the side chat, a
// Status · Usage · State card), then a ready plan not set aside.
func (m *model) screenKind() string {
	planWaits := m.planReviewReady() && string(m.specCard.blueprint) != m.cardLeft
	switch {
	case m.planReviewOpen():
		return "plan"
	case m.menu != nil:
		return "menu"
	case m.modelPickerStage == 1:
		return "picker1"
	case m.modelPickerStage >= 2:
		return "picker2"
	case m.connectionStep > 0:
		return "connect"
	case m.side != nil:
		return "side"
	case m.infoCard != nil:
		return "info"
	case planWaits:
		return "plan"
	}
	return ""
}
