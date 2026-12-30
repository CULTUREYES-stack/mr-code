package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type pickerProvider struct{ id, label, endpoint, protocol string }

// pickerProviders are the makers and clouds first, then the services that pass
// requests on to them, and last an address of the owner's own.
var pickerProviders = []pickerProvider{
	{"openai", "OpenAI Chat Completions", openAIURL, ""},
	{"responses", "OpenAI Responses", openAIURL, openai.Responses},
	{"anthropic", "Anthropic Messages", anthropicURL, openai.Messages},
	{"alibaba", "Alibaba Cloud Model Studio", openai.AlibabaURL, ""},
	{"groq", "Groq", groqURL, ""},
	{"bedrock", "Amazon Bedrock", "", ""},
	{"azure", "Azure OpenAI", "", ""},
	{"ollama", "Ollama", "http://127.0.0.1:11434/v1", ""},
	{"together", "Together AI", togetherURL, ""},
	{"requesty", "Requesty", requestyURL, ""},
	{"requesty-eu", "Requesty EU", requestyEUURL, ""},
	{"openrouter", "OpenRouter", openRouterURL, ""},
	{"custom", "Custom OpenAI-compatible provider", "", ""},
}

func (m *model) activePickerProvider() int {
	for i, item := range pickerProviders {
		if item.endpoint != "" && item.endpoint == m.baseURL && item.protocol == m.protocol || item.id == cloudOf(m.baseURL+"/") {
			return i
		}
	}
	return len(pickerProviders) - 1
}

func (m *model) enterPicker(stage int) tea.Cmd {
	focus := m.openPicker(stage)
	if stage == 2 && m.client != nil && !m.checking && (len(m.modelCatalog) == 0 || time.Since(m.catalogUpdated) > 10*time.Minute) {
		return tea.Batch(focus, m.checkConnection(openai.Config{}, false))
	}
	return focus
}

// openPicker shows the picker without asking the provider in use again.
func (m *model) openPicker(stage int) tea.Cmd {
	m.pickerAssignment, m.otherFor = "", ""
	m.backupAdding, m.backupFrom, m.backupModels = false, nil, nil
	m.modelPickerStage, m.modelPickerIndex = stage, 0
	m.modelSearch = textinput.New()
	m.modelSearch.Placeholder = "Search names or model IDs"
	m.modelSearch.Width = max(1, m.width-8)
	m.input.Blur()
	if stage >= 2 {
		if stage > 2 {
			m.modelSearch.Placeholder = "Search names or sources"
		}
		return m.modelSearch.Focus()
	}
	if m.client != nil && len(m.modelCatalog) != 0 {
		m.modelPickerIndex = m.activePickerProvider()
	} else if m.client != nil && !m.checking {
		return m.checkConnection(openai.Config{}, false)
	}
	return nil
}

func (m *model) pickModelFor(command string) tea.Cmd {
	cmd := m.enterPicker(2)
	m.pickerAssignment = command
	return cmd
}

// pickerCatalog is the list on screen: the connected provider's, or the one a
// backup is chosen from.
func (m *model) pickerCatalog() []openai.Model {
	if m.backupFrom != nil {
		return withFreeGroup(m.backupModels)
	}
	return withFreeGroup(m.modelCatalog)
}

func (m *model) pickerRows() []openai.Model {
	query := strings.ToLower(strings.TrimSpace(m.modelSearch.Value()))
	if query == "" {
		return m.pickerCatalog()
	}
	var matches []openai.Model
	for _, entry := range m.pickerCatalog() {
		if strings.Contains(strings.ToLower(entry.ID+" "+entry.Name), query) {
			matches = append(matches, entry)
		}
	}
	return matches
}

// familyName is the name a model shares with its relatives: the letters its
// own name starts with, whoever serves it (qwen/qwen3.8-flash and
// Qwen/Qwen4-35B are both qwen). Bedrock writes the place and the maker
// before it: us.anthropic.claude-opus is claude.
func familyName(id string) string {
	name := strings.ToLower(id[strings.LastIndex(id, "/")+1:])
	for {
		maker, rest, ok := strings.Cut(name, ".")
		if !ok || strings.IndexFunc(maker, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' }) >= 0 ||
			strings.IndexFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) }) < 2 {
			break
		}
		name = rest
	}
	if end := strings.IndexFunc(name, func(r rune) bool { return !unicode.IsLetter(r) }); end > 0 {
		return name[:end]
	}
	return name
}

// byFamily puts relatives next to each other, families by name, and models
// with no relatives last. Inside a family the provider's order stays.
func byFamily(models []openai.Model) []openai.Model {
	count := map[string]int{}
	for _, entry := range models {
		count[familyName(entry.ID)]++
	}
	sorted := slices.Clone(models)
	slices.SortStableFunc(sorted, func(a, b openai.Model) int {
		x, y := familyName(a.ID), familyName(b.ID)
		if alone, other := count[x] == 1, count[y] == 1; alone != other {
			if alone {
				return 1
			}
			return -1
		}
		return strings.Compare(x, y)
	})
	return sorted
}

// familyHeads names the family above its first row; models with no relatives
// share one heading, when there are families to tell them from.
func familyHeads(rows []openai.Model) []string {
	count := map[string]int{}
	for _, entry := range rows {
		count[familyName(entry.ID)]++
	}
	heads, last := make([]string, len(rows)), ""
	for i, entry := range rows {
		head := familyName(entry.ID)
		if count[head] == 1 {
			head = "others"
		}
		if head != last && (head != "others" || i > 0) {
			heads[i] = head
		}
		last = head
	}
	return heads
}

func (m *model) updateModelPicker(key tea.KeyMsg) tea.Cmd {
	count := len(pickerProviders)
	var rows []openai.Model
	if m.modelPickerStage == 2 {
		rows = m.pickerRows()
		count = len(rows)
	}
	page := m.pickerPage()
	switch key.String() {
	case "ctrl+b", "ctrl+k":
		if m.modelPickerStage == 2 && m.pickerAssignment == "" && m.backupFrom == nil && m.baseURL == openRouterURL {
			m.modelPickerStage = 0
			m.catalogAfterConnect = true
			if key.String() == "ctrl+b" {
				openPage(openRouterKeys)
			}
			return m.startConnection("openrouter", true)
		}
	case "esc", "ctrl+c":
		if m.modelPickerStage == 2 && key.String() == "esc" {
			if m.pickerAssignment != "" {
				menu := "/team"
				if m.pickerAssignment == "/backup add" {
					menu = "/backup"
				}
				m.modelPickerStage, m.pickerAssignment = 0, ""
				m.backupFrom, m.backupModels = nil, nil
				_, cmd := m.runCommand(menu)
				return tea.Batch(cmd, m.input.Focus())
			}
			return m.enterPicker(1)
		}
		m.modelPickerStage = 0
		m.backupFrom, m.backupModels = nil, nil
		if m.backupAdding {
			m.backupAdding = false
			m.backupMenu("")
		}
		if m.otherFor != "" {
			m.otherFor, m.pickerAssignment = "", ""
			m.teamMenu()
		}
		return m.input.Focus()
	case "tab":
		// A team role can come from another provider; Main stays where it is.
		if m.modelPickerStage == 2 && teamRole(m.pickerAssignment) {
			m.otherFor = m.pickerAssignment
			m.backupFrom, m.backupModels = nil, nil
			m.modelPickerStage, m.modelPickerIndex = 1, 0
			return nil
		}
	case "up":
		m.modelPickerIndex = max(0, m.modelPickerIndex-1)
	case "down":
		m.modelPickerIndex = min(max(0, count-1), m.modelPickerIndex+1)
	case "pgup":
		m.modelPickerIndex = max(0, m.modelPickerIndex-page)
	case "pgdown":
		m.modelPickerIndex = min(max(0, count-1), m.modelPickerIndex+page)
	case "enter":
		if m.modelPickerStage == 1 {
			choice := pickerProviders[m.modelPickerIndex]
			if m.backupAdding || m.otherFor != "" {
				m.modelPickerStage = 0
				return m.startConnection(choice.id, false)
			}
			if m.modelPickerIndex == m.activePickerProvider() && len(m.modelCatalog) != 0 && m.client != nil {
				return m.enterPicker(2)
			}
			m.modelPickerStage = 0
			m.catalogAfterConnect = true
			return m.startConnection(choice.id, false)
		}
		if count != 0 {
			// The list may have become shorter while it was open.
			m.modelPickerIndex = min(m.modelPickerIndex, len(rows)-1)
			m.modelPickerStage = 0
			chosen := rows[m.modelPickerIndex].ID
			if m.pickerAssignment != "" {
				assignment := m.pickerAssignment
				m.pickerAssignment = ""
				if from := m.backupFrom; from != nil && assignment == "/backup add" {
					m.addBackup(from.BaseURL, from.Protocol, rows[m.modelPickerIndex])
					m.backupFrom, m.backupModels = nil, nil
					return m.input.Focus()
				}
				if from := m.backupFrom; from != nil {
					entry := rows[m.modelPickerIndex]
					if chosen == freeModels {
						entry = m.chooseFree(from.BaseURL, from.Protocol, m.backupModels)
						chosen = entry.ID
					}
					if why := m.placedElsewhere(chosen, assignment, from.BaseURL, from.Protocol); why != "" {
						m.backupFrom, m.backupModels = nil, nil
						m.addBlock("notice", "Team", why)
						return m.input.Focus()
					}
					m.placeMember(chosen, from.BaseURL, from.Protocol, entry)
					m.backupFrom, m.backupModels = nil, nil
					_, cmd := m.runCommand(assignment + " " + chosen)
					return tea.Batch(cmd, m.input.Focus())
				}
				member := rows[m.modelPickerIndex]
				if chosen == freeModels && assignment != "/backup add" {
					member = m.chooseFree(m.baseURL, m.protocol, m.modelCatalog)
					chosen = member.ID
				}
				if teamRole(assignment) {
					if why := m.placedElsewhere(chosen, assignment, m.baseURL, m.protocol); why != "" {
						m.addBlock("notice", "Team", why)
						return m.input.Focus()
					}
					m.placeMember(chosen, m.baseURL, m.protocol, member)
				}
				if assignment != "/model" {
					_, cmd := m.runCommand(assignment + " " + chosen)
					return tea.Batch(cmd, m.input.Focus())
				}
			}
			entry := rows[m.modelPickerIndex]
			var keep tea.Cmd
			if from := m.backupFrom; from != nil {
				// A model of another provider is chosen: Main moves there now.
				to, models := *from, m.backupModels
				m.backupFrom, m.backupModels = nil, nil
				if chosen == freeModels {
					entry = m.chooseFree(to.BaseURL, to.Protocol, models)
					chosen = entry.ID
				}
				to.Model = chosen
				client, err := openai.New(to)
				if err != nil {
					m.addBlock("notice", "API connection", friendlyError(err))
					return m.input.Focus()
				}
				keep = m.moveMain(client, to)
				m.useCatalog(models)
			}
			if chosen == freeModels {
				entry = m.chooseFree(m.baseURL, m.protocol, m.modelCatalog)
				chosen = entry.ID
			}
			m.selectModel(chosen)
			if m.baseURL == openRouterURL && m.apiKey == "" {
				return m.startConnection("openrouter", true)
			}
			return tea.Batch(keep, m.effortMenu(entry), m.input.Focus())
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

// pickerPage is how many models, two rows each, the list shows at once.
func (m *model) pickerPage() int {
	if m.airy() {
		return max(1, (m.height-16)/2)
	}
	return max(1, (m.height-14)/2)
}

func (m *model) modelPickerView(width int) string {
	var lines []string
	page := m.pickerPage()
	if m.modelPickerStage == 1 {
		page *= 2 // a provider takes one row
		start := min(max(0, m.modelPickerIndex-page+1), max(0, len(pickerProviders)-page))
		for i := start; i < min(len(pickerProviders), start+page); i++ {
			item := pickerProviders[i]
			label, status := item.label, ""
			if m.client != nil && i == m.activePickerProvider() {
				status = successStyle.Render("  ✓")
			}
			if i == m.modelPickerIndex {
				label = accentBold.Render(label)
			}
			lines = append(lines, ansi.Truncate(rowCursor(i == m.modelPickerIndex)+label+status, width, "…"))
		}
		return m.card(accentBold.Render("Choose a provider"), lines, "↑↓ choose · Enter opens · Esc closes", width+4)
	}
	rows := m.pickerRows()
	heading, back := "Choose a model", "Esc providers"
	if m.backupFrom != nil {
		heading += " from " + hostOf(m.backupFrom.BaseURL)
		if m.pickerAssignment == "" {
			back = shortModel(m.modelName) + " stays until you choose · " + back
		}
	}
	if m.pickerAssignment != "" {
		heading, back = "Choose a model for the "+roleName(m.pickerAssignment), "Tab another provider · Esc team"
		if m.backupFrom != nil {
			heading += " from " + hostOf(m.backupFrom.BaseURL)
		}
		if m.pickerAssignment == "/backup add" {
			heading, back = "Choose a backup model", "Esc backups"
		}
	}
	head := accentBold.Render(heading) + dimStyle.Render(fmt.Sprintf(" · %d of %d", len(rows), len(m.pickerCatalog())))
	lines = append(lines, m.modelSearch.View())
	heads := familyHeads(rows)
	// A model takes two lines and a family's heading one: as many rows show
	// as fit above and including the chosen one, then below it.
	cost := func(i int) int {
		if heads[i] != "" {
			return 3
		}
		return 2
	}
	start, end, room := min(m.modelPickerIndex, len(rows)), min(m.modelPickerIndex, len(rows)), page*2
	if end < len(rows) {
		room -= cost(end)
		end++
	}
	for start > 0 && room >= cost(start-1) {
		start--
		room -= cost(start)
	}
	for end < len(rows) && room >= cost(end) {
		room -= cost(end)
		end++
	}
	for i := start; i < end; i++ {
		item := rows[i]
		if heads[i] != "" {
			lines = append(lines, accentStyle.Render(ansi.Truncate(heads[i], width, "…")))
		}
		label := item.Name
		if label == "" {
			label = item.DisplayName
		}
		if label == "" {
			label = item.ID
		}
		if label = ansi.Strip(label); i == m.modelPickerIndex {
			label = accentBold.Render(label)
		}
		if item.ID == m.modelName && m.pickerAssignment == "" {
			label += successStyle.Render("  ✓")
		}
		lines = append(lines, ansi.Truncate(rowCursor(i == m.modelPickerIndex)+label, width, "…"))
		detail := m.pickerDetail(item)
		lines = append(lines, dimStyle.Render(ansi.Truncate("  "+detail, width, "…")))
	}
	if len(rows) == 0 {
		lines = append(lines, dimStyle.Render("  No matching models."))
	}
	if m.pickerAssignment == "" && m.baseURL == openRouterURL && m.apiKey == "" {
		lines = append(lines, dimStyle.Render("Ctrl+B get an API key · Ctrl+K enter a key"))
	}
	return m.card(head, lines, "↑↓ choose · Enter picks · type to search · "+back, width+4)
}

// pickerDetail is what a row says of its model: the price, the memory, and
// what it has shown in the role it is being chosen for.
func (m *model) pickerDetail(item openai.Model) string {
	detail := cmp.Or(item.Pricing.Yuan, priceOf(item.Pricing.Prompt, item.Pricing.Completion, item.Pricing.Request))
	if len(item.Pricing.Above) > 0 {
		detail = "from " + detail // a longer request costs more
	}
	if item.ContextLength > 0 {
		detail += fmt.Sprintf(" · %d context", item.ContextLength)
	}
	role, place := "Main", m.baseURL
	switch name, special := strings.CutPrefix(m.pickerAssignment, "/specialist "); {
	case special:
		role = "Specialist · " + name
	case m.pickerAssignment == "/orchestra":
		role = "Coder"
	case strings.HasPrefix(m.pickerAssignment, "/advisor"):
		role = "Advisor"
	}
	if m.backupFrom != nil {
		place = m.backupFrom.BaseURL
	}
	if seen := m.seen.of(role, place, item.ID); seen.Answers > 0 || seen.Handoffs != "" {
		detail += " · " + capability{seen: seen}.shown()
	}
	return detail
}

// priceOf says a price as the provider reports it: for a million tokens, and
// for each request where it takes one.
func priceOf(prompt, completion, request json.Number) string {
	in, inErr := prompt.Float64()
	out, outErr := completion.Float64()
	if inErr != nil || outErr != nil || in < 0 || out < 0 || math.IsInf(in*1e6, 0) || math.IsInf(out*1e6, 0) {
		return "Price unknown"
	}
	each, _ := request.Float64()
	if in == 0 && out == 0 {
		if each > 0 {
			return fmt.Sprintf("$%.4g per request", each)
		}
		return "Free"
	}
	price := fmt.Sprintf("$%.4g in / $%.4g out per 1M", in*1e6, out*1e6)
	if each > 0 {
		price += fmt.Sprintf(" + $%.4g per request", each)
	}
	return price
}

// roleName says a team role the way the owner reads it.
func roleName(assignment string) string {
	switch assignment {
	case "/orchestra":
		return "Coder"
	case "/advisor":
		return "advisor"
	case "/model":
		return "main role"
	}
	if old, ok := strings.CutPrefix(assignment, "/advisor swap "); ok {
		return "advisor in place of " + old
	}
	return strings.TrimPrefix(strings.TrimPrefix(assignment, "/specialist "), "/") + " specialist"
}

// teamRole is a picker choosing the Coder, an advisor or a specialist: the
// roles that may come from another provider than Main's.
func teamRole(assignment string) bool {
	return assignment != "" && assignment != "/model" && assignment != "/backup add"
}
