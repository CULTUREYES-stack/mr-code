package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// freeModels is the row, and the word after /backup add, for every free model
// of a provider as one group that takes turns.
const freeModels = "free"

// freeIn lists a provider's free models that can do the work (they call
// tools), the ones that hold the longest conversation first. A model whose
// price the provider does not say is not called free.
func freeIn(models []openai.Model) []openai.Model {
	var free []openai.Model
	for _, entry := range models {
		if strings.HasPrefix(entry.ID, "~") || priceOf(entry.Pricing.Prompt, entry.Pricing.Completion, entry.Pricing.Request) != "Free" ||
			entry.Supports != nil && !slices.Contains(entry.Supports, "tools") {
			continue
		}
		free = append(free, entry)
	}
	slices.SortStableFunc(free, func(a, b openai.Model) int { return b.ContextLength - a.ContextLength })
	return free
}

// withFreeGroup puts the group above a provider's list when it has one.
func withFreeGroup(models []openai.Model) []openai.Model {
	free := freeIn(models)
	if len(free) < 2 {
		return models
	}
	group := openai.Model{ID: freeModels, Name: fmt.Sprintf("All free models (%d), one goes on when another stops", len(free))}
	group.Pricing.Prompt, group.Pricing.Completion = "0", "0"
	return append([]openai.Model{group}, models...)
}

// freeGroup is the group as a line of the backup list.
func freeGroup(place, protocol string, models []openai.Model) backupModel {
	group := backupModel{BaseURL: place, Protocol: protocol, Model: freeModels, In: "0", Out: "0"}
	for _, entry := range freeIn(models) {
		group.Group = append(group.Group, backupModel{Model: entry.ID, Context: entry.ContextLength})
	}
	return group
}

// refreshFree follows the provider's list: free models come and go.
func (m *model) refreshFree(place string, models []openai.Model) {
	if !slices.ContainsFunc(m.backupList, func(entry backupModel) bool { return entry.BaseURL == place && len(entry.Group) > 0 }) {
		return
	}
	// Another window may have changed the list.
	m.loadBackups()
	for i, entry := range m.backupList {
		if entry.BaseURL != place || len(entry.Group) == 0 {
			continue
		}
		now := freeGroup(place, entry.Protocol, models)
		now.Without = entry.Without
		if len(now.Group) > 0 && !slices.EqualFunc(now.Group, entry.Group, func(a, b backupModel) bool { return a.Model == b.Model && a.Context == b.Context }) {
			list := slices.Clone(m.backupList)
			list[i] = now
			m.saveBackups(list)
		}
	}
}

// chooseFree is the group chosen for a role: its first model is the role's
// own, and the group goes on the backup list, so the others take over.
func (m *model) chooseFree() string {
	group := freeGroup(m.baseURL, m.protocol, m.modelCatalog)
	if len(group.Group) == 0 {
		return ""
	}
	if !slices.ContainsFunc(m.backupList, func(have backupModel) bool { return have.BaseURL == m.baseURL && len(have.Group) > 0 }) {
		m.saveBackups(append(slices.Clone(m.backupList), group))
	}
	m.addBlock("notice", "Free models", fmt.Sprintf("%s answers first. When it stops, the next of the %d free models goes on. /backup shows them.", shortModel(group.Group[0].Model), len(group.Group)))
	return group.Group[0].Model
}

// members are the models a line of the list stands for, in order.
func (b backupModel) members() []backupModel {
	if len(b.Group) == 0 {
		return []backupModel{b}
	}
	var out []backupModel
	for _, member := range b.Group {
		if slices.Contains(b.Without, member.Model) {
			continue
		}
		member.BaseURL, member.Protocol, member.In, member.Out = b.BaseURL, b.Protocol, "0", "0"
		out = append(out, member)
	}
	return out
}

// name is the line's name on screen.
func (b backupModel) name() string {
	if len(b.Group) == 0 {
		return b.Model
	}
	return fmt.Sprintf("All free models (%d)", len(b.members()))
}
