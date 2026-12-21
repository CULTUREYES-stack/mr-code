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
	// Group is every free model of the provider as one line of the list;
	// Without names the ones the owner left out.
	Group   []backupModel `json:",omitempty"`
	Without []string      `json:",omitempty"`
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
	if data, err := os.ReadFile(backupsPath()); err == nil {
		_ = json.Unmarshal(data, &m.backupList)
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
		list[i] = provider.Backup{Place: entry.BaseURL, Model: entry.Model, Room: roomFor(entry.Context), Open: func() (provider.Provider, error) {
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
		return m.client
	}
	return m.backups.Through(m.client, m.baseURL)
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
	switch text := why.Error(); {
	case strings.Contains(text, "HTTP 402"):
		reason = "no credit left there"
	case strings.Contains(text, "HTTP 401"):
		reason = "its provider refused the key"
	}
	m.notify(fmt.Sprintf("Backup %s was passed over: %s (%s).", shortModel(model.Model), reason, hostOf(model.Place)))
}

func ranOut(why error, until time.Time) string {
	if strings.Contains(why.Error(), "HTTP 402") {
		return "has no credit left"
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

// backupMenu shows the list in its order and changes it.
func (m *model) backupMenu() {
	var items []menuItem
	for i, entry := range m.backupList {
		items = append(items, menuItem{label: fmt.Sprintf("%d. %s", i+1, entry.name()), detail: entry.detail(), pick: func(m *model) tea.Cmd {
			change := func(command string) func(m *model) tea.Cmd {
				return func(m *model) tea.Cmd { _, cmd := m.runCommand(command); return cmd }
			}
			rows := []menuItem{{label: "Remove it", pick: change("/backup remove " + strconv.Itoa(i+1))}}
			if i > 0 {
				rows = append([]menuItem{{label: "Move it up", detail: "it is tried earlier", pick: change("/backup up " + strconv.Itoa(i+1))}}, rows...)
			}
			for _, member := range entry.Group {
				label, does := "Leave out "+member.Model, "leave"
				if slices.Contains(entry.Without, member.Model) {
					label, does = "Put back "+member.Model, "back"
				}
				rows = append(rows, menuItem{label: label, detail: fmt.Sprintf("%d context", member.Context), pick: change("/backup " + does + " " + strconv.Itoa(i+1) + " " + member.Model)})
			}
			m.openMenu(entry.name(), rows).back = func(m *model) { m.backupMenu() }
			return nil
		}})
	}
	if m.client != nil {
		items = append(items, menuItem{label: "Add a model from " + hostOf(m.baseURL), detail: "the provider in use", pick: func(m *model) tea.Cmd { return m.pickModelFor("/backup add") }})
	}
	items = append(items, menuItem{label: "Add a model from another provider", detail: "your main model stays", pick: func(m *model) tea.Cmd {
		if m.busy || m.working || m.checking {
			m.waitsForWork("backup")
			return nil
		}
		m.backupAdding = true
		m.modelPickerStage, m.modelPickerIndex = 1, 0
		m.input.Blur()
		return nil
	}})
	if len(m.backupList) > 0 {
		items = append(items, menuItem{label: "Remove them all", detail: "a busy model is waited for", pick: func(m *model) tea.Cmd { _, cmd := m.runCommand("/backup off"); return cmd }})
	}
	m.openMenu("Backup models, tried in this order when a model runs out", items)
}

func (b backupModel) detail() string {
	return hostOf(b.BaseURL) + " · " + priceOf(b.In, b.Out, b.Each)
}

func (m *model) handleBackup(parts []string) (*model, tea.Cmd) {
	if len(parts) == 1 {
		m.loadBackups()
		m.backupMenu()
		return m, nil
	}
	list := append([]backupModel(nil), m.backupList...)
	at := 0
	if len(parts) >= 3 && parts[1] != "add" {
		at, _ = strconv.Atoi(parts[2])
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
	case len(parts) == 2 && parts[1] == "off":
		list = nil
	case len(parts) == 4 && at >= 1 && at <= len(list) && (parts[1] == "leave" || parts[1] == "back"):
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
		m.addBlock("notice", "Backup models", "Use /backup, /backup add <model-id>, /backup add free, /backup up <number>, /backup remove <number> or /backup off.")
		return m, nil
	}
	m.saveBackups(list)
	if len(list) == 0 {
		m.addBlock("notice", "Backup models", "None. When a model runs out, Mr. Code waits for it.")
		return m, nil
	}
	m.backupMenu()
	return m, nil
}

func (m *model) addBackup(place, protocol string, entry openai.Model) {
	for _, have := range m.backupList {
		if have.BaseURL == place && have.Model == entry.ID {
			m.backupMenu()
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
		m.backupMenu()
		return
	}
	m.saveBackups(append(append([]backupModel(nil), m.backupList...), backupModel{BaseURL: place, Protocol: protocol, Model: entry.ID, Context: entry.ContextLength, In: entry.Pricing.Prompt, Out: entry.Pricing.Completion, Each: entry.Pricing.Request}))
	m.backupMenu()
}

// backupCatalog opens another provider's list to choose a backup from; the
// provider in use stays.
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
	assignment := "/backup add"
	if m.otherFor != "" {
		assignment = m.otherFor
	}
	open := m.enterPicker(2)
	m.backupFrom, m.backupModels = &from, byFamily(msg.models)
	m.pickerAssignment = assignment
	return tea.Batch(keep, open)
}
