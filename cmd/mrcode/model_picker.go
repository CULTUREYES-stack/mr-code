package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type pickerProvider struct{ id, label, endpoint, protocol string }
type extensionChoice struct{ name, detail, action string }

var pickerProviders = []pickerProvider{
	{"openrouter", "OpenRouter", openRouterURL, ""},
	{"openai", "OpenAI Chat Completions", openAIURL, ""},
	{"responses", "OpenAI Responses", openAIURL, openai.Responses},
	{"anthropic", "Anthropic Messages", anthropicURL, openai.Messages},
	{"ollama", "Ollama", "http://127.0.0.1:11434/v1", ""},
	{"custom", "Custom OpenAI-compatible provider", "", ""},
}

func (m *model) activePickerProvider() int {
	for i, item := range pickerProviders {
		if item.endpoint != "" && item.endpoint == m.baseURL && item.protocol == m.protocol {
			return i
		}
	}
	return len(pickerProviders) - 1
}

func (m *model) enterPicker(stage int) tea.Cmd {
	m.pickerAssignment = ""
	m.modelPickerStage, m.modelPickerIndex = stage, 0
	m.extensionDetail = ""
	m.extensionEditing = false
	m.extensionOffset = 0
	m.modelSearch = textinput.New()
	m.modelSearch.Placeholder = "Search names or model IDs"
	m.modelSearch.Width = max(1, m.width-8)
	m.input.Blur()
	if stage >= 2 {
		if stage == 2 && m.client != nil && !m.checking && (len(m.modelCatalog) == 0 || time.Since(m.catalogUpdated) > 10*time.Minute) {
			return tea.Batch(m.modelSearch.Focus(), m.checkConnection(openai.Config{}, false))
		}
		if stage > 2 {
			m.modelSearch.Placeholder = "Search names or sources"
		}
		return m.modelSearch.Focus()
	}
	if m.client != nil && len(m.modelCatalog) != 0 {
		m.modelPickerIndex = m.activePickerProvider()
	} else if m.client != nil {
		return m.checkConnection(openai.Config{}, false)
	}
	return nil
}

func (m *model) pickModelFor(command string) tea.Cmd {
	cmd := m.enterPicker(2)
	m.pickerAssignment = command
	return cmd
}

func (m *model) pickerRows() []openai.Model {
	query := strings.ToLower(strings.TrimSpace(m.modelSearch.Value()))
	if query == "" {
		return m.modelCatalog
	}
	var matches []openai.Model
	for _, entry := range m.modelCatalog {
		if strings.Contains(strings.ToLower(entry.ID+" "+entry.Name), query) {
			matches = append(matches, entry)
		}
	}
	return matches
}

func (m *model) updateModelPicker(key tea.KeyMsg) tea.Cmd {
	if m.extensionEditing {
		switch key.String() {
		case "esc", "ctrl+c":
			m.extensionEditing = false
			return m.modelSearch.Focus()
		case "enter":
			text := strings.TrimSpace(m.extensionInput.Value())
			parts := strings.Fields(text)
			m.extensionEditing = false
			if m.modelPickerStage == 4 && len(parts) > 1 && parts[0] == "/mcps" {
				return tea.Batch(m.modelSearch.Focus(), m.mcpCommand(text))
			}
			if m.modelPickerStage == 3 && len(parts) > 1 && parts[0] == "/skills" {
				body, err := m.skills(parts)
				if err != nil {
					body = err.Error()
				}
				m.extensionDetail = body
				m.extensionOffset = 0
			}
			return m.modelSearch.Focus()
		default:
			var cmd tea.Cmd
			m.extensionInput, cmd = m.extensionInput.Update(key)
			return cmd
		}
	}
	count := len(pickerProviders)
	var rows []openai.Model
	var choices []extensionChoice
	if m.modelPickerStage == 2 {
		rows = m.pickerRows()
		count = len(rows)
	} else if m.modelPickerStage > 2 {
		choices = m.extensionRows()
		count = len(choices)
	}
	page := max(1, (m.height-12)/2)
	switch key.String() {
	case "ctrl+b", "ctrl+k":
		if (m.modelPickerStage == 3 || m.modelPickerStage == 4) && key.String() == "ctrl+k" {
			text := "/skills "
			if m.modelPickerStage == 4 {
				text = "/mcps "
			}
			if count != 0 {
				text = choices[m.modelPickerIndex].action
			}
			m.extensionEditing = true
			m.modelSearch.Blur()
			m.extensionInput = textinput.New()
			m.extensionInput.Width = max(1, m.width-8)
			m.extensionInput.SetValue(text)
			m.extensionInput.CursorEnd()
			return m.extensionInput.Focus()
		}
		if m.modelPickerStage == 2 && m.pickerAssignment == "" && m.baseURL == openRouterURL {
			m.modelPickerStage = 0
			m.catalogAfterConnect = true
			return m.startConnection("openrouter", key.String() == "ctrl+b")
		}
	case "d":
		if m.modelPickerStage == 5 && count > 0 {
			id := choices[m.modelPickerIndex].name
			m.modelPickerStage = 0
			m.input.SetValue("/sessions delete " + id)
			m.input.CursorEnd()
			return m.input.Focus()
		}
	case "esc", "ctrl+c":
		if m.modelPickerStage > 2 && m.extensionDetail != "" && key.String() == "esc" {
			m.extensionDetail = ""
			return nil
		}
		if m.modelPickerStage == 2 && key.String() == "esc" {
			if m.pickerAssignment != "" {
				_, cmd := m.runCommand("/team")
				return cmd
			}
			return m.enterPicker(1)
		}
		m.modelPickerStage = 0
		return m.input.Focus()
	case "up":
		m.modelPickerIndex = max(0, m.modelPickerIndex-1)
	case "down":
		m.modelPickerIndex = min(max(0, count-1), m.modelPickerIndex+1)
	case "pgup":
		if m.modelPickerStage > 2 && m.extensionDetail != "" {
			m.extensionOffset = max(0, m.extensionOffset-page)
			return nil
		}
		m.modelPickerIndex = max(0, m.modelPickerIndex-page)
	case "pgdown":
		if m.modelPickerStage > 2 && m.extensionDetail != "" {
			m.extensionOffset = min(max(0, len(strings.Split(wrapANSI(m.extensionDetail, max(1, m.width-2)), "\n"))-1), m.extensionOffset+page)
			return nil
		}
		m.modelPickerIndex = min(max(0, count-1), m.modelPickerIndex+page)
	case "enter":
		if m.modelPickerStage == 1 {
			choice := pickerProviders[m.modelPickerIndex]
			if m.modelPickerIndex == m.activePickerProvider() && len(m.modelCatalog) != 0 && m.client != nil {
				return m.enterPicker(2)
			}
			m.modelPickerStage = 0
			m.catalogAfterConnect = true
			return m.startConnection(choice.id, false)
		}
		if count != 0 {
			stage := m.modelPickerStage
			if stage == 6 {
				choice := choices[m.modelPickerIndex]
				if choice.action == "/orchestra off" || choice.action == "/advisor off" {
					_, cmd := m.runCommand(choice.action)
					_, reopen := m.runCommand("/team")
					return tea.Batch(cmd, reopen)
				}
				return m.pickModelFor(choice.action)
			}
			if stage == 3 {
				body, err := m.skills([]string{"/skills", "show", choices[m.modelPickerIndex].name})
				if err != nil {
					body = err.Error()
				}
				m.extensionDetail = body
				m.extensionOffset = 0
				return nil
			}
			if stage == 4 {
				choice := choices[m.modelPickerIndex]
				m.mcpCommand("/mcps show " + choice.name)
				return nil
			}
			if stage == 5 {
				if m.busy {
					m.extensionDetail = "Finish or cancel the current turn before switching conversations."
					m.extensionOffset = 0
					return nil
				}
				if err := m.resume(choices[m.modelPickerIndex].name); err != nil {
					m.extensionDetail = err.Error()
					m.extensionOffset = 0
					return nil
				}
				m.modelPickerStage = 0
				return m.input.Focus()
			}
			m.modelPickerStage = 0
			if m.pickerAssignment != "" {
				assignment := m.pickerAssignment
				m.pickerAssignment = ""
				if assignment != "/model" {
					_, cmd := m.runCommand(assignment + " " + rows[m.modelPickerIndex].ID)
					return tea.Batch(cmd, m.input.Focus())
				}
			}
			m.selectModel(rows[m.modelPickerIndex].ID)
			if m.baseURL == openRouterURL && m.apiKey == "" {
				return m.startConnection("openrouter", true)
			}
			return m.input.Focus()
		}
	default:
		if m.modelPickerStage >= 2 {
			before := m.modelSearch.Value()
			var cmd tea.Cmd
			m.modelSearch, cmd = m.modelSearch.Update(key)
			if m.modelSearch.Value() != before {
				m.modelPickerIndex = 0
			}
			return cmd
		}
	}
	return nil
}

func (m *model) extensionRows() []extensionChoice {
	query := strings.ToLower(strings.TrimSpace(m.modelSearch.Value()))
	if query == "" {
		return m.extensionChoices
	}
	var rows []extensionChoice
	exact := -1
	for _, choice := range m.extensionChoices {
		if strings.Contains(strings.ToLower(choice.name+" "+choice.detail), query) {
			if strings.EqualFold(choice.name, query) {
				exact = len(rows)
			}
			rows = append(rows, choice)
		}
	}
	if exact > 0 {
		selected := rows[exact]
		copy(rows[1:exact+1], rows[:exact])
		rows[0] = selected
	}
	return rows
}

func (m *model) modelPickerView(width int) string {
	style := lipgloss.NewStyle().Bold(true).Foreground(accent)
	var lines []string
	page := max(1, (m.height-12)/2)
	if m.modelPickerStage == 1 {
		lines = append(lines, style.Render("Choose a provider"))
		start := min(max(0, m.modelPickerIndex-page+1), max(0, len(pickerProviders)-page))
		for i := start; i < min(len(pickerProviders), start+page); i++ {
			item := pickerProviders[i]
			status := " · set up"
			if m.client != nil && i == m.activePickerProvider() {
				status = " · current"
			}
			cursor := "  "
			if i == m.modelPickerIndex {
				cursor = "› "
			}
			lines = append(lines, ansi.Truncate(cursor+item.label+status, width, "…"))
		}
		return strings.Join(append(lines, "↑↓ choose · Enter opens · Esc closes"), "\n")
	}
	if m.modelPickerStage > 2 {
		heading := "Browse skills"
		switch m.modelPickerStage {
		case 4:
			heading = "Browse MCP servers"
		case 5:
			heading = "Saved sessions"
		case 6:
			heading = "Choose a team role"
		}
		if m.extensionEditing {
			return style.Render(heading) + "\n" + m.extensionInput.View() + "\nEnter runs command · Esc returns to list"
		}
		rows := m.extensionRows()
		lines = append(lines, style.Render(fmt.Sprintf("%s · %d of %d", heading, len(rows), len(m.extensionChoices))), m.modelSearch.View())
		start := min(max(0, m.modelPickerIndex-page+1), max(0, len(rows)-page))
		for i := start; i < min(len(rows), start+page); i++ {
			cursor := "  "
			if i == m.modelPickerIndex {
				cursor = "› "
			}
			label := rows[i].name + " · " + rows[i].detail
			if m.modelPickerStage == 5 {
				label = rows[i].detail
			}
			lines = append(lines, ansi.Truncate(cursor+ansi.Strip(label), width, "…"))
		}
		if len(rows) > 0 && m.modelPickerStage != 5 {
			lines = append(lines, ansi.Truncate("Next: "+rows[m.modelPickerIndex].action, width, "…"))
		} else if len(rows) == 0 {
			message := "No matches."
			if len(m.extensionChoices) == 0 && m.modelPickerStage == 3 {
				message = "No skills found. Add skills.md or .agents/skills/<name>/SKILL.md."
			}
			if len(m.extensionChoices) == 0 && m.modelPickerStage == 4 {
				message = "No servers found. Press Ctrl+K to enter a setup command."
			}
			lines = append(lines, message)
		}
		if m.modelPickerStage == 5 {
			return strings.Join(append(lines, "↑↓ choose · Enter resumes · d prepares removal · Esc back"), "\n")
		}
		if m.modelPickerStage == 6 {
			return strings.Join(append(lines, "↑↓ choose · Enter opens · Esc closes"), "\n")
		}
		return strings.Join(append(lines, "↑↓ choose · Enter details · Ctrl+K edit command · Esc back"), "\n")
	}
	rows := m.pickerRows()
	heading, back := "Choose a model", "Esc providers"
	if m.pickerAssignment != "" {
		heading, back = "Choose a model for "+strings.TrimPrefix(m.pickerAssignment, "/"), "Esc team"
	}
	lines = append(lines, style.Render(fmt.Sprintf("%s · %d of %d", heading, len(rows), len(m.modelCatalog))), m.modelSearch.View())
	start := min(max(0, m.modelPickerIndex-page+1), max(0, len(rows)-page))
	for i := start; i < min(len(rows), start+page); i++ {
		item := rows[i]
		cursor := "  "
		if i == m.modelPickerIndex {
			cursor = "› "
		}
		label := item.Name
		if label == "" {
			label = item.DisplayName
		}
		if label == "" {
			label = item.ID
		}
		lines = append(lines, ansi.Truncate(cursor+ansi.Strip(label), width, "…"))
		in, inErr := item.Pricing.Prompt.Float64()
		out, outErr := item.Pricing.Completion.Float64()
		detail := "Price unavailable"
		if inErr == nil && outErr == nil && in >= 0 && out >= 0 && !math.IsInf(in*1e6, 0) && !math.IsInf(out*1e6, 0) {
			detail = fmt.Sprintf("$%.4g in / $%.4g out per 1M", in*1e6, out*1e6)
		}
		if item.ContextLength > 0 {
			detail += fmt.Sprintf(" · %d context", item.ContextLength)
		}
		lines = append(lines, ansi.Truncate("  "+detail, width, "…"))
	}
	if len(rows) == 0 {
		lines = append(lines, "No matching models.")
	}
	if m.pickerAssignment == "" && m.baseURL == openRouterURL && m.apiKey == "" {
		lines = append(lines, "Ctrl+B get an API key · Ctrl+K enter a key")
	}
	return strings.Join(append(lines, "↑↓ / PgUp PgDn · Enter selects · "+back), "\n")
}
