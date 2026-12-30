package main

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// A team mixes providers: Main on one, the Coder, an advisor or a specialist
// on another. A member chosen from another provider keeps its place; the
// others are called through Main's.

// keyFor is the key kept for a provider: typed in this window, in the
// environment, or remembered.
func keyFor(keys map[string]string, stateDir, place string) string {
	if key := keys[place]; key != "" {
		return key
	}
	if key := providerEnvKey(place); key != "" {
		return key
	}
	return (&model{stateDir: stateDir}).rememberedProvider(place).Key
}

// members are the models of the team other than Main.
func (m *model) members() []string {
	ids := append([]string{m.coderModel}, m.judgeModels...)
	return append(ids, slices.Sorted(maps.Values(m.specialists))...)
}

// memberPlaces are the places of the members in the team now.
func (m *model) memberPlaces() map[string]backupModel {
	var kept map[string]backupModel
	for _, id := range m.members() {
		if place, ok := m.teamPlaces[id]; ok && id != "" {
			if kept == nil {
				kept = map[string]backupModel{}
			}
			kept[id] = place
		}
	}
	return kept
}

// memberProvider is the connection a member is called through: its own
// provider when it was chosen from another one, Main's otherwise.
func (m *model) memberProvider(id string, mains provider.Provider) provider.Provider {
	place, ok := m.teamPlaces[id]
	if !ok || place.BaseURL == m.baseURL && place.Protocol == m.protocol {
		return mains
	}
	client, err := place.open(id, keyFor(m.knownKeys, m.stateDir, place.BaseURL))
	if err != nil {
		return cannotAsk{fmt.Errorf("%s at %s cannot be asked: %w", id, hostOf(place.BaseURL), err)}
	}
	// The owner's backup models stand in for it too when it runs out.
	if m.backups != nil {
		return m.project.HideFrom(m.backups.Through(client, place.BaseURL))
	}
	return m.project.HideFrom(client)
}

// opened are the connections to other places, kept for the next question: each
// knows its model's longest reply and what the provider turned down.
var opened sync.Map

// open is the connection to a model at this place.
func (b backupModel) open(id, key string) (*openai.Client, error) {
	place := [4]string{b.BaseURL, b.Protocol, id, key}
	if kept, ok := opened.Load(place); ok {
		return kept.(*openai.Client), nil
	}
	client, err := openai.New(openai.Config{BaseURL: b.BaseURL, APIKey: key, Model: id, Protocol: b.Protocol})
	if err != nil {
		return nil, err
	}
	client.UseAnswerRooms([]openai.Model{{ID: id, ContextLength: b.Context, MaxOutput: b.MaxOutput}})
	kept, _ := opened.LoadOrStore(place, client)
	return kept.(*openai.Client), nil
}

// cannotAsk answers for a member whose own provider cannot be opened: Main's
// never stands in for it unasked.
type cannotAsk struct{ why error }

func (c cannotAsk) Stream(context.Context, provider.Request) (provider.Stream, error) {
	return nil, c.why
}

// placedElsewhere says why a model cannot be called at place for a role: the
// team has it in another role at another provider, and each model has one.
func (m *model) placedElsewhere(id, assignment, place, protocol string) string {
	other := assignment != "/orchestra" && id == m.coderModel || slices.Contains(m.judgeModels, id)
	for name, held := range m.specialists {
		other = other || held == id && assignment != "/specialist "+name
	}
	at, ok := m.teamPlaces[id]
	if !ok {
		at.BaseURL, at.Protocol = m.baseURL, m.protocol
	}
	if !other || at.BaseURL == place && at.Protocol == protocol {
		return ""
	}
	return fmt.Sprintf("%s is on the team already, called at %s. Choose it there, or remove it from that role first.", id, hostOf(at.BaseURL))
}

// placeMember records where a member was chosen from; Main's provider needs
// no record. A new map each time: a turn may be reading the old one.
func (m *model) placeMember(id, place, protocol string, entry openai.Model) {
	places := maps.Clone(m.teamPlaces)
	if places == nil {
		places = map[string]backupModel{}
	}
	delete(places, id)
	if place != m.baseURL || protocol != m.protocol {
		places[id] = placedModel(id, place, protocol, entry)
	}
	m.teamPlaces = places
}

// placedModel is a model at a provider, with what that provider's list says.
func placedModel(id, place, protocol string, entry openai.Model) backupModel {
	levels, own := ownThinking(entry)
	return backupModel{Efforts: levels, Thinks: own, BaseURL: place, Protocol: protocol, Model: id, Context: entry.ContextLength, Reread: entry.Pricing.Cached, Above: entry.Pricing.Above, Yuan: entry.Pricing.Yuan, In: entry.Pricing.Prompt, Out: entry.Pricing.Completion, Each: entry.Pricing.Request, Supports: entry.Supports, Inputs: entry.Architecture.InputModalities, MaxOutput: entry.MaxOutput}
}

// factsMsg is what another provider's list says now.
type factsMsg struct {
	place, protocol string
	models          []openai.Model
}

// askPlaces asks the other providers of the team and of the backup list what
// their models hold, cost and take now. One that does not answer changes
// nothing: what was known stays.
func (m *model) askPlaces() []tea.Cmd {
	var asks []tea.Cmd
	asked := map[[2]string]bool{{m.baseURL, m.protocol}: true}
	for _, entry := range append(slices.Collect(maps.Values(m.memberPlaces())), m.backupList...) {
		at := [2]string{entry.BaseURL, entry.Protocol}
		if asked[at] || entry.Off || entry.Paused || entry.BaseURL == "" {
			continue
		}
		asked[at] = true
		client, err := openai.New(openai.Config{BaseURL: entry.BaseURL, APIKey: keyFor(m.knownKeys, m.stateDir, entry.BaseURL), Protocol: entry.Protocol})
		if err != nil {
			continue
		}
		asks = append(asks, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			models, err := client.Models(ctx)
			if err != nil {
				return nil
			}
			return factsMsg{at[0], at[1], models}
		})
	}
	return asks
}

// useFacts gives the team's members and the backup models what their
// provider's list says now.
func (m *model) useFacts(facts factsMsg) {
	now := func(entry backupModel) backupModel {
		i := slices.IndexFunc(facts.models, func(listed openai.Model) bool { return listed.ID == entry.Model })
		if i < 0 || entry.BaseURL != facts.place || entry.Protocol != facts.protocol || len(entry.Group) > 0 {
			return entry
		}
		fresh := placedModel(entry.Model, entry.BaseURL, entry.Protocol, facts.models[i])
		fresh.Off, fresh.Paused = entry.Off, entry.Paused
		if fresh.Context == 0 {
			fresh.Context = entry.Context
		}
		return fresh
	}
	places := maps.Clone(m.teamPlaces) // a turn may be reading the old one
	for id, entry := range places {
		places[id] = now(entry)
	}
	m.teamPlaces = places
	m.refreshFree(facts.place, facts.models)
	list := slices.Clone(m.backupList)
	for i, entry := range list {
		list[i] = now(entry)
	}
	if !reflect.DeepEqual(list, m.backupList) {
		m.saveBackups(list)
	} else {
		m.useBackups()
	}
}

// keepTeamWhere keeps the team when Main moves to another provider: who was
// on the old one is called there still, and who is on the new one joins
// Main's.
func (m *model) keepTeamWhere(place, protocol string) {
	if m.baseURL == "" {
		m.judgeModels, m.coderModel, m.specialists, m.teamPlaces = nil, "", nil, nil
		return
	}
	places := map[string]backupModel{}
	for _, id := range m.members() {
		if id == "" {
			continue
		}
		at, ok := m.teamPlaces[id]
		if !ok {
			at = backupModel{BaseURL: m.baseURL, Protocol: m.protocol, Model: id}
			if i := slices.IndexFunc(m.modelCatalog, func(entry openai.Model) bool { return entry.ID == id }); i >= 0 {
				at = placedModel(id, m.baseURL, m.protocol, m.modelCatalog[i])
			}
		}
		if at.BaseURL != place || at.Protocol != protocol {
			places[id] = at
		}
	}
	m.teamPlaces = places
}

// memberLabel is a member's model, with its provider when it is not Main's.
func (m *model) memberLabel(id string) string {
	if place, ok := m.teamPlaces[id]; ok && (place.BaseURL != m.baseURL || place.Protocol != m.protocol) {
		return id + " · " + hostOf(place.BaseURL)
	}
	return id
}

// sayMissingMembers tells the owner, once, when a team member called through
// Main's provider is not offered there. Nothing is changed or swapped in.
func (m *model) sayMissingMembers() {
	if len(m.models) == 0 {
		return
	}
	roles := [][2]string{{"Coder", m.coderModel}}
	for _, id := range m.judgeModels {
		roles = append(roles, [2]string{"Advisor", id})
	}
	for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
		roles = append(roles, [2]string{"Specialist " + name, m.specialists[name]})
	}
	var missing []string
	for _, role := range roles {
		id := role[1]
		if place, ok := m.teamPlaces[id]; id == "" || ok && (place.BaseURL != m.baseURL || place.Protocol != m.protocol) {
			continue // a member on its own provider is called there
		}
		if !slices.Contains(m.models, id) {
			missing = append(missing, role[0]+" "+id)
		}
	}
	said := m.baseURL + "\x00" + strings.Join(missing, "\x00")
	if said == m.teamMissing {
		return
	}
	m.teamMissing = said
	if len(missing) > 0 {
		m.addBlock("notice", "Team", fmt.Sprintf("%s does not offer: %s. /team chooses another.", hostOf(m.baseURL), strings.Join(missing, ", ")))
	}
}
