package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// backupModel is a model the owner lets go on when another runs out, at any
// provider. No key is in it.
type backupModel struct {
	BaseURL, Model string
	Protocol       string      `json:",omitempty"`
	Context        int         `json:",omitempty"`
	In, Out, Each  json.Number `json:",omitempty"`
	// Reread is the price of what the provider remembers from the request before.
	Reread json.Number `json:",omitempty"`
	// Supports and Inputs are what its provider's list says the model takes.
	Supports, Inputs []string `json:",omitempty"`
	MaxOutput        int      `json:",omitempty"`
	// Efforts are the levels of thinking its list offers, Thinks its own.
	Efforts []string `json:",omitempty"`
	Thinks  string   `json:",omitempty"`
	// Group is every free model of the provider as one line of the list;
	// Without names the ones the owner left out.
	Group   []backupModel `json:",omitempty"`
	Without []string      `json:",omitempty"`
	// Off keeps the line on the list without using it.
	Off bool `json:",omitempty"`
	// Paused is the switch for the whole list, on every line of it, so each
	// line keeps its own choice.
	Paused bool `json:",omitempty"`
}

// onlyThis makes the list what it shows when one model is turned on while
// all are off: that one on, the others off.
func onlyThis(list []backupModel, at int) {
	if !slices.ContainsFunc(list, func(entry backupModel) bool { return entry.Paused }) {
		return
	}
	for i := range list {
		list[i].Paused, list[i].Off = false, i != at
	}
}

// leaveAllBut leaves out every free model of a line that shows them all off.
func (b *backupModel) leaveAllBut(id string) {
	b.Without = nil
	for _, member := range b.Group {
		if member.Model != id {
			b.Without = append(b.Without, member.Model)
		}
	}
}

// backupsPath holds the owner's list, one for every project.
func backupsPath() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "backups.json")
}

// loadBackups reads the list, also when another window changed it.
func (m *model) loadBackups() {
	m.backupList = nil
	data, err := os.ReadFile(backupsPath())
	if err == nil {
		err = json.Unmarshal(data, &m.backupList)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) && !m.backupsBad {
		m.backupsBad = true // said once
		m.addBlock("notice", "Backup models", "Your list cannot be read, so none is in use: "+err.Error()+"\nIt is in "+backupsPath()+". A new list is saved beside it; yours is kept.")
	}
	m.useBackups()
}

func (m *model) useBackups() {
	if m.backups == nil {
		m.backups = &provider.Backups{Moved: m.backupMoved, Refused: m.backupRefused}
	}
	keys := map[string]string{}
	for place, key := range m.providerKeys {
		keys[place] = key
	}
	if m.baseURL != "" && m.apiKey != "" {
		keys[m.baseURL] = m.apiKey
	}
	stateDir := m.stateDir
	var all []backupModel
	for _, entry := range m.backupList {
		all = append(all, entry.members()...)
	}
	list := make([]provider.Backup, len(all))
	for i, entry := range all {
		list[i] = provider.Backup{Place: entry.BaseURL, Model: entry.Model, Room: roomFor(entry.Context, entry.MaxOutput), Open: func() (provider.Provider, error) {
			return openai.New(openai.Config{BaseURL: entry.BaseURL, APIKey: keyFor(keys, stateDir, entry.BaseURL), Model: entry.Model, Protocol: entry.Protocol})
		}}
	}
	m.backups.Set(list)
	m.knownKeys = keys
	for _, place := range m.memberPlaces() {
		all = append(all, place)
	}
	m.spend.backupPrices(all)
}

func (m *model) saveBackups(list []backupModel) {
	data, err := json.Marshal(list)
	if err == nil {
		err = writeState(backupsPath(), data, false)
	}
	if err != nil {
		m.addBlock("notice", "Backup models", "The list could not be saved: "+err.Error())
		return
	}
	m.backupList = list
	m.useBackups()
}

// provider is the connection every role asks through: its own models, and the
// owner's backup models when one has run out.
func (m *model) provider() provider.Provider {
	if m.backups == nil {
		return m.project.HideFrom(m.client)
	}
	return m.project.HideFrom(m.backups.Through(m.client, m.baseURL))
}

// servingModel is the model that answers now for the one chosen.
func (m *model) servingModel(chosen string) string {
	if m.backups == nil || len(m.backupList) == 0 {
		return chosen
	}
	return m.backups.Serving(m.baseURL, chosen).Model
}

// backupMoved tells the owner, in one line, that another model goes on.
func (m *model) backupMoved(model, to provider.Backup, why error, until time.Time) {
	logEvent("backup", model.Model+" -> "+to.Model, why)
	if m.notify == nil {
		return
	}
	if why == nil {
		m.notify(shortModel(model.Model) + " is back and goes on from here.")
		return
	}
	m.notify(fmt.Sprintf("%s %s. %s goes on from the same place (%s).", shortModel(model.Model), ranOut(why, until), shortModel(to.Model), hostOf(to.Place)))
}

// backupRefused says why a model on the list was passed over.
func (m *model) backupRefused(model provider.Backup, why error) {
	logEvent("backup", "passed over "+model.Model, why)
	if m.notify == nil {
		return
	}
	reason := "its provider does not accept it"
	var out *provider.Out
	switch text := why.Error(); {
	case errors.As(why, &out):
		reason = "it " + out.Why
	case !strings.Contains(text, "HTTP "):
		reason = "it could not be reached: " + strings.TrimSpace(text)
	case strings.Contains(text, "HTTP 402"):
		reason = "no credit left there"
	case strings.Contains(text, "HTTP 401"):
		reason = "its provider refused the key"
	case strings.Contains(text, "HTTP 422"):
		reason = "its provider refused this conversation"
	}
	m.step(fmt.Sprintf("Backup %s was passed over: %s (%s).", shortModel(model.Model), reason, hostOf(model.Place)))
}

func ranOut(why error, until time.Time) string {
	var out *provider.Out
	if errors.As(why, &out) {
		return out.Why
	}
	if strings.Contains(why.Error(), "HTTP 402") {
		return "has no credit left"
	}
	if strings.Contains(why.Error(), "HTTP 422") {
		return "refused this conversation"
	}
	var busy *provider.Busy
	if errors.As(why, &busy) && busy.Wait > time.Minute {
		return "reached its limit until " + until.Local().Format("15:04")
	}
	return "is too busy"
}

func shortModel(id string) string { return id[strings.LastIndex(id, "/")+1:] }

func hostOf(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
}

// backupMenu shows every backup model by name, on or off, in the order they
// are tried, and changes them; focus is the row that stays chosen.
func (m *model) backupMenu(focus string) {
	var items []menuItem
	change := func(command string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd { _, cmd := m.runCommand(command); return cmd }
	}
	on := backupsOn(m.backupList)
	if len(m.backupList) > 0 {
		switchRow := menuItem{label: "Backups are on", detail: fmt.Sprintf("%s when one runs out; choose it to turn them all off", map[bool]string{true: "1 model goes on", false: fmt.Sprint(on, " models go on")}[on == 1]), state: "on", pick: change("/backup off")}
		if on == 0 {
			switchRow = menuItem{label: "Backups are off", detail: "a model that runs out is waited for; choose it to turn them on", state: "off", pick: change("/backup on")}
		}
		items = append(items, switchRow)
	}
	for i, entry := range m.backupList {
		n := strconv.Itoa(i + 1)
		heading := fmt.Sprintf("%d. %s · %s", i+1, entry.name(), hostOf(entry.BaseURL))
		if len(entry.Group) == 0 {
			state, does := "on", "Turn it off"
			if len(entry.members()) == 0 {
				state, does = "off", "Turn it on"
			}
			rows := []menuItem{{label: does, pick: change("/backup " + map[string]string{"off": "on", "on": "off"}[state] + " " + n)}}
			if i > 0 {
				rows = append(rows, menuItem{label: "Move it up", detail: "it is tried earlier", pick: change("/backup up " + n)})
			}
			rows = append(rows, menuItem{label: "Remove it", pick: change("/backup remove " + n)})
			items = append(items, menuItem{label: entry.Model, detail: entry.detail(), group: heading, state: state, pick: func(m *model) tea.Cmd {
				m.openMenu(entry.Model, rows).back = func(m *model) { m.backupMenu(n) }
				return nil
			}})
			continue
		}
		for _, member := range entry.Group {
			state, does := "on", "leave"
			if entry.Off || entry.Paused || slices.Contains(entry.Without, member.Model) {
				state, does = "off", "back"
			}
			items = append(items, menuItem{label: member.Model, detail: groupedDigits(member.Context) + " context", group: heading, state: state, pick: change("/backup " + does + " " + n + " " + member.Model)})
		}
		if i > 0 {
			items = append(items, menuItem{label: "Move the free models up", detail: "they are tried earlier", group: heading, pick: change("/backup up " + n)})
		}
		items = append(items, menuItem{label: "Remove the free models", detail: "from " + hostOf(entry.BaseURL), group: heading, pick: change("/backup remove " + n)})
	}
	if m.client != nil {
		items = append(items, menuItem{label: "Add a model from " + hostOf(m.baseURL), detail: "the provider in use", group: "Add or remove", pick: func(m *model) tea.Cmd { return m.pickModelFor("/backup add") }})
	}
	items = append(items, menuItem{label: "Add a model from another provider", detail: "your main model stays", group: "Add or remove", pick: func(m *model) tea.Cmd {
		if m.busy || m.working || m.switching {
			m.waitsForWork("backup")
			return nil
		}
		m.backupAdding = true
		m.modelPickerStage, m.modelPickerIndex = 1, 0
		m.input.Blur()
		return nil
	}})
	if len(m.backupList) > 0 {
		items = append(items, menuItem{label: "Remove them all", detail: "a model that runs out is waited for", group: "Add or remove", pick: change("/backup clear")})
	}
	shown := m.openMenu("Backup models, tried in this order when a model runs out", items)
	for i, item := range items {
		// The row just changed stays under the cursor.
		model := item.state != "" && strings.HasPrefix(item.group, focus+". ")
		if focus == "switch" && i == 0 || focus != "" && focus != "switch" && (item.label == focus && item.state != "" || model) {
			shown.index = i
			break
		}
	}
}

// backupsOn counts the models that go on now.
func backupsOn(list []backupModel) int {
	n := 0
	for _, entry := range list {
		n += len(entry.members())
	}
	return n
}

// groupedDigits writes 1048576 as 1,048,576.
func groupedDigits(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (b backupModel) detail() string {
	return hostOf(b.BaseURL) + " · " + priceOf(b.In, b.Out, b.Each)
}

func (m *model) handleBackup(parts []string) (*model, tea.Cmd) {
	if len(parts) == 1 {
		m.loadBackups()
		m.backupMenu("")
		return m, nil
	}
	list := append([]backupModel(nil), m.backupList...)
	at, focus := 0, ""
	if len(parts) >= 3 && parts[1] != "add" {
		at, _ = strconv.Atoi(parts[2])
		focus = parts[2]
	}
	switch {
	case len(parts) == 3 && parts[1] == "add" && parts[2] == freeModels && len(freeIn(m.modelCatalog)) == 0:
		m.addBlock("notice", "Backup models", hostOf(m.baseURL)+" lists no model as free.")
		return m, nil
	case len(parts) == 3 && parts[1] == "add" && m.baseURL != "":
		for _, entry := range m.modelCatalog {
			if entry.ID == parts[2] {
				m.addBackup(m.baseURL, m.protocol, entry)
				return m, nil
			}
		}
		m.addBackup(m.baseURL, m.protocol, openai.Model{ID: parts[2]})
		return m, nil
	case len(parts) == 2 && parts[1] == "clear":
		list = nil
	case len(parts) == 2 && (parts[1] == "off" || parts[1] == "on"):
		for i := range list {
			list[i].Paused = parts[1] == "off"
		}
		if parts[1] == "on" && backupsOn(list) == 0 {
			// Every one was off by itself: the switch turns them all on.
			for i := range list {
				list[i].Off, list[i].Without = false, nil
			}
		}
		focus = "switch"
	case len(parts) == 3 && at >= 1 && at <= len(list) && (parts[1] == "off" || parts[1] == "on"):
		if parts[1] == "on" {
			onlyThis(list, at-1)
		}
		list[at-1].Off = parts[1] == "off"
	case len(parts) == 4 && at >= 1 && at <= len(list) && (parts[1] == "leave" || parts[1] == "back"):
		focus = parts[3]
		if line := &list[at-1]; parts[1] == "back" && (line.Off || line.Paused) {
			onlyThis(list, at-1)
			line.Off = false
			line.leaveAllBut(parts[3])
			break
		}
		without := slices.DeleteFunc(slices.Clone(list[at-1].Without), func(id string) bool { return id == parts[3] })
		if parts[1] == "leave" {
			without = append(without, parts[3])
		}
		list[at-1].Without = without
	case parts[1] == "remove" && at >= 1 && at <= len(list):
		list = append(list[:at-1], list[at:]...)
	case parts[1] == "up" && at >= 2 && at <= len(list):
		list[at-2], list[at-1] = list[at-1], list[at-2]
	default:
		m.addBlock("notice", "Backup models", "Use /backup, /backup add <model-id>, /backup add free, /backup on, /backup off, /backup up <number>, /backup remove <number> or /backup clear.")
		return m, nil
	}
	m.saveBackups(list)
	if len(list) == 0 {
		m.addBlock("notice", "Backup models", "None. When a model runs out, Mr. Code waits for it.")
		return m, nil
	}
	m.backupMenu(focus)
	return m, nil
}

func (m *model) addBackup(place, protocol string, entry openai.Model) {
	for _, have := range m.backupList {
		if have.BaseURL == place && have.Model == entry.ID {
			m.backupMenu("")
			return
		}
	}
	if entry.ID == freeModels {
		models := m.modelCatalog
		if m.backupFrom != nil {
			models = m.backupModels
		}
		m.backupFrom, m.backupModels = nil, nil
		m.saveBackups(append(slices.Clone(m.backupList), freeGroup(place, protocol, models)))
		m.backupMenu("")
		return
	}
	m.saveBackups(append(append([]backupModel(nil), m.backupList...), backupModel{BaseURL: place, Protocol: protocol, Model: entry.ID, Context: entry.ContextLength, Reread: entry.Pricing.Cached, In: entry.Pricing.Prompt, Out: entry.Pricing.Completion, Each: entry.Pricing.Request}))
	m.backupMenu("")
}

// backupCatalog opens another provider's list, to choose a backup, a team
// member or a new Main from; the provider in use stays meanwhile.
func (m *model) backupCatalog(msg connectionMsg) tea.Cmd {
	m.catalogAfterConnect = false
	from := msg.config
	from.BaseURL = strings.TrimRight(from.BaseURL, "/")
	var keep tea.Cmd
	if from.APIKey != "" {
		if m.providerKeys == nil {
			m.providerKeys = make(map[string]string)
		}
		m.providerKeys[from.BaseURL] = from.APIKey
		if providerEnvKey(from.BaseURL) != from.APIKey && m.rememberedProvider(from.BaseURL).Key != from.APIKey {
			keep = keepProviderKey(providerProfile{BaseURL: from.BaseURL, Key: from.APIKey, Protocol: from.Protocol}, false)
		}
	}
	assignment := ""
	switch {
	case m.otherFor != "":
		assignment = m.otherFor
	case m.backupAdding:
		assignment = "/backup add"
	}
	m.refreshFree(from.BaseURL, msg.models)
	open := m.openPicker(2)
	m.backupFrom, m.backupModels = &from, byFamily(msg.models)
	m.pickerAssignment = assignment
	return tea.Batch(keep, open)
}
