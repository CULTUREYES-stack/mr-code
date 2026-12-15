package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

// Spending limits in dollars, chosen in /settings; 0 is no limit.
var (
	spendLimitChat = 0
	spendLimitPlan = 0
)

// spendMeter counts what every model call costs: the main model, the Coder,
// the advisor, chat naming and summaries all stream through the provider
// client, which reports each call's usage here.
type spendMeter struct {
	mu        sync.Mutex
	prices    map[string][2]float64
	estimated bool
	chat      string
	chatSpent float64
	plan      string
	planSpent float64
	// hit names the limit that paused the work: "chat" or "plan".
	hit string
}

func newSpendMeter() *spendMeter {
	s := &spendMeter{}
	openai.OnUsage = s.add
	return s
}

// setPrices keeps each model's price per million tokens from the catalog.
func (s *spendMeter) setPrices(models []openai.Model) {
	if s == nil {
		return
	}
	prices := map[string][2]float64{}
	for _, entry := range models {
		prompt, err1 := entry.Pricing.Prompt.Float64()
		completion, err2 := entry.Pricing.Completion.Float64()
		if err1 == nil && err2 == nil {
			prices[entry.ID] = [2]float64{prompt * 1e6, completion * 1e6}
		}
	}
	s.mu.Lock()
	s.prices = prices
	s.mu.Unlock()
}

func readSpend(path string) float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	return v
}

func chatSpendPath(session string) string {
	if session == "" {
		return ""
	}
	return strings.TrimSuffix(session, ".json") + ".spend"
}

// follow points the meter at the chat and the plan the next calls belong to.
func (s *spendMeter) follow(chat, plan string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if chat != s.chat || chat == "" {
		s.chat, s.chatSpent = chat, readSpend(chatSpendPath(chat))
	}
	if plan != s.plan {
		s.plan, s.planSpent = plan, readSpend(plan)
	}
}

// onChat points the meter at a chat it is not on yet, such as one just opened
// again; on the same chat, the plan it follows stays.
func (s *spendMeter) onChat(chat string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	other := s.chat != chat
	s.mu.Unlock()
	if other {
		s.follow(chat, "")
	}
}

// saved gives a new chat's spend to the file it was just saved as; a chat
// opened again goes on from what its file holds.
func (s *spendMeter) saved(chat string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chat == "" {
		s.chat = chat
		s.chatSpent += readSpend(chatSpendPath(chat))
		s.keep()
	}
}

// keep writes the chat's and the plan's spend, for the next run.
func (s *spendMeter) keep() {
	for path, spent := range map[string]float64{chatSpendPath(s.chat): s.chatSpent, s.plan: s.planSpent} {
		if path != "" && spent > 0 {
			_ = writeState(path, []byte(strconv.FormatFloat(spent, 'f', -1, 64)), false)
		}
	}
}

func (s *spendMeter) add(model string, u provider.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.charge(s.chat, s.plan, model, u)
}

// payer charges the chat and plan followed now, for a call that can end after
// the owner has moved to another chat.
func (s *spendMeter) payer() func(string, provider.Usage) {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, plan := s.chat, s.plan
	return func(model string, u provider.Usage) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.charge(chat, plan, model, u)
	}
}

// charge adds a call's cost to a chat and its plan; s.mu is held.
func (s *spendMeter) charge(chat, plan, model string, u provider.Usage) {
	var cost float64
	if u.Cost != nil {
		cost = *u.Cost
	} else if price, ok := s.prices[model]; ok {
		cost = (float64(u.PromptTokens)*price[0] + float64(u.CompletionTokens)*price[1]) / 1e6
		s.estimated = s.estimated || cost > 0
	}
	if cost <= 0 {
		return
	}
	if chat == s.chat {
		s.chatSpent += cost
	} else {
		addSpend(chatSpendPath(chat), cost)
	}
	if plan != "" && plan == s.plan {
		s.planSpent += cost
	} else {
		addSpend(plan, cost)
	}
	s.keep()
}

// addSpend adds to the spend kept for a chat or plan the meter is not on.
func addSpend(path string, cost float64) {
	if path != "" {
		_ = writeState(path, []byte(strconv.FormatFloat(readSpend(path)+cost, 'f', -1, 64)), false)
	}
}

// over names the first limit the spend reached, or "".
func (s *spendMeter) over() (string, float64, int) {
	if s == nil {
		return "", 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case spendLimitPlan > 0 && s.plan != "" && s.planSpent >= float64(spendLimitPlan):
		return "plan", s.planSpent, spendLimitPlan
	case spendLimitChat > 0 && s.chatSpent >= float64(spendLimitChat):
		return "chat", s.chatSpent, spendLimitChat
	}
	return "", 0, 0
}

// spendOK runs before each model call: over a limit, the work pauses.
func (m *model) spendOK() error {
	which, reason := m.spend.reached()
	if which == "" {
		return nil
	}
	m.spend.mu.Lock()
	m.spend.hit = which
	m.spend.mu.Unlock()
	return errors.New("Paused: " + reason + ". Choose a new limit to continue, or stop here.")
}

// reached names the limit the spend reached and says it in words, or "".
func (s *spendMeter) reached() (which, reason string) {
	which, spent, limit := s.over()
	if which == "" {
		return "", ""
	}
	return which, fmt.Sprintf("this %s has spent %s of its %s limit (spend_limit_%s)", which, money(spent), money(float64(limit)), which)
}

// spendLine is the footer's spend, against the limit when one is set.
func (m *model) spendLine() (string, bool) {
	if m.spend == nil {
		return "", false
	}
	m.spend.mu.Lock()
	defer m.spend.mu.Unlock()
	switch {
	case spendLimitPlan > 0 && m.spend.plan != "":
		return money(m.spend.planSpent) + " / " + money(float64(spendLimitPlan)), m.spend.estimated
	case spendLimitChat > 0:
		return money(m.spend.chatSpent) + " / " + money(float64(spendLimitChat)), m.spend.estimated
	case m.spend.chatSpent > 0:
		return money(m.spend.chatSpent), m.spend.estimated
	}
	return "", false
}

// spendMenu opens after a spending pause: a higher limit continues the
// work, or it stops here.
func (m *model) spendMenu() {
	if m.spend == nil {
		return
	}
	m.spend.mu.Lock()
	which := m.spend.hit
	m.spend.hit = ""
	spent := m.spend.chatSpent
	if which == "plan" {
		spent = m.spend.planSpent
	}
	m.spend.mu.Unlock()
	if which == "" {
		return
	}
	key := "spend_limit_" + which
	var items []menuItem
	for _, v := range []int{1, 2, 5, 10, 20, 50, 100, 200} {
		if float64(v) <= spent {
			continue
		}
		value := v
		items = append(items, menuItem{label: fmt.Sprintf("Continue with a $%d limit", v), pick: func(m *model) tea.Cmd {
			m.handleSettings([]string{"/settings", key, strconv.Itoa(value)})
			return m.sendMessage("continue")
		}})
	}
	items = append(items,
		menuItem{label: "Continue with no limit", detail: "spend_limit_" + which + " 0", pick: func(m *model) tea.Cmd {
			m.handleSettings([]string{"/settings", key, "0"})
			return m.sendMessage("continue")
		}},
		menuItem{label: "Stop here", detail: "the work waits; /work continues it", pick: func(m *model) tea.Cmd { return nil }})
	m.openMenu(fmt.Sprintf("This %s reached its spending limit (%s spent)", which, money(spent)), items).number = func(m *model, v int) tea.Cmd {
		m.handleSettings([]string{"/settings", key, strconv.Itoa(v)})
		return m.sendMessage("continue")
	}
}

func (m *model) planSpendPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "spend")
}
