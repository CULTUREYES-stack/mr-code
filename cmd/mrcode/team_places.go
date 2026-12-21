package main

import (
	"maps"
	"slices"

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
	client, err := openai.New(openai.Config{BaseURL: place.BaseURL, APIKey: keyFor(m.knownKeys, m.stateDir, place.BaseURL), Model: id, Protocol: place.Protocol})
	if err != nil {
		logEvent("team", "cannot open "+place.BaseURL+" for "+id, err)
		return mains
	}
	// The owner's backup models stand in for it too when it runs out.
	if m.backups != nil {
		return m.backups.Through(client, place.BaseURL)
	}
	return client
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
		places[id] = backupModel{BaseURL: place, Protocol: protocol, Model: id, Context: entry.ContextLength, In: entry.Pricing.Prompt, Out: entry.Pricing.Completion}
	}
	m.teamPlaces = places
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
				at.Context, at.In, at.Out = m.modelCatalog[i].ContextLength, m.modelCatalog[i].Pricing.Prompt, m.modelCatalog[i].Pricing.Completion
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
