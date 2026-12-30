package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	// spendNotice tells the owner each time a chat passes another such amount.
	spendNotice = 10
)

// spendMeter counts what every model call costs: the main model, the Coder,
// the advisor, chat naming and summaries all stream through the provider
// client, which reports each call's usage here.
type spendMeter struct {
	mu sync.Mutex
	// flying is how many agents' calls are under way, dearest what one call
	// cost at most, and landed closes when one ends.
	flying    int
	dearest   float64
	landed    chan struct{}
	prices    map[string]modelPrice
	backups   map[string]modelPrice
	estimated bool
	chat      string
	chatSpent float64
	plan      string
	planSpent float64
	// hit names the limit that paused the work: "chat" or "plan".
	hit string
	// models is what each model cost in this chat.
	models map[string]float64
	// told is the last whole step of spend_notice the owner was told about.
	told int
	// warned holds the shares of a limit the owner was already told about.
	warned map[string]bool
	// short says why what is left of a limit may not do for the open tasks,
	// and shortOf which limit; the next step asks the owner.
	short, shortOf string
	// trouble waits to be told once: a cost that is not counted.
	trouble []string
	silent  map[string]bool
}

// tell keeps one line for the owner, once; s.mu is held.
func (s *spendMeter) tell(line string) {
	if s.silent[line] {
		return
	}
	if s.silent == nil {
		s.silent = map[string]bool{}
	}
	s.silent[line], s.trouble = true, append(s.trouble, line)
}

func newSpendMeter() *spendMeter {
	s := &spendMeter{}
	openai.OnUsage = s.add
	return s
}

// modelPrice is what a model costs, in dollars for a token. reread is what the
// provider remembers from the request before; without a price of its own it
// counts as new.
type modelPrice struct {
	in, out, reread, written float64
	// above are the prices of requests longer than over tokens.
	over  int
	above []modelPrice
}

func priceFrom(p openai.Price, above ...openai.PriceAbove) (modelPrice, bool) {
	in, err1 := p.Prompt.Float64()
	out, err2 := p.Completion.Float64()
	reread, err := p.Cached.Float64()
	if err != nil {
		reread = in
	}
	written, err := p.Written.Float64()
	if err != nil {
		written = in
	}
	price := modelPrice{in: in, out: out, reread: reread, written: written}
	for _, step := range above {
		if more, ok := priceFrom(step.Price); ok {
			more.over = step.Over
			price.above = append(price.above, more)
		}
	}
	return price, err1 == nil && err2 == nil
}

func (p modelPrice) of(u provider.Usage) float64 {
	at := p
	for _, step := range p.above {
		if u.PromptTokens > step.over && step.over >= at.over {
			at = step
		}
	}
	old := min(max(u.CachedTokens, 0), u.PromptTokens)
	made := min(max(u.CacheWriteTokens, 0), u.PromptTokens-old)
	return float64(u.PromptTokens-old-made)*at.in + float64(made)*max(at.written, at.in) + float64(old)*at.reread + float64(u.CompletionTokens)*at.out
}

// setPrices keeps each model's price from the catalog.
func (s *spendMeter) setPrices(models []openai.Model) {
	if s == nil {
		return
	}
	prices := map[string]modelPrice{}
	for _, entry := range models {
		if price, ok := priceFrom(entry.Pricing.Price, entry.Pricing.Above...); ok {
			prices[entry.ID] = price
		}
	}
	s.mu.Lock()
	s.prices = prices
	s.mu.Unlock()
}

// backupPrices keeps the prices of the backup models, which another provider
// lists.
func (s *spendMeter) backupPrices(list []backupModel) {
	if s == nil {
		return
	}
	prices := map[string]modelPrice{}
	for _, entry := range list {
		if price, ok := priceFrom(openai.Price{Prompt: entry.In, Completion: entry.Out, Cached: entry.Reread}, entry.Above...); ok {
			prices[entry.Model] = price
		}
	}
	s.mu.Lock()
	s.backups = prices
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

// spentOn is what a chat's or plan's file holds; one that cannot be read is
// told, for the limit counts from it. s.mu is held.
func (s *spendMeter) spentOn(path string) float64 {
	data, err := os.ReadFile(path)
	if err == nil {
		_, err = strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	}
	if path != "" && err != nil && !errors.Is(err, os.ErrNotExist) {
		s.tell("What was spent before could not be read (" + filepath.Base(path) + "), so the cost and the limit count from now.")
	}
	return readSpend(path)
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
		s.chat, s.chatSpent = chat, s.spentOn(chatSpendPath(chat))
		s.models, s.told = readModelSpend(chat), s.steps(s.chatSpent)
	}
	if plan != s.plan {
		s.plan, s.planSpent = plan, s.spentOn(plan)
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
		for model, spent := range readModelSpend(chat) {
			s.charged(model, spent)
		}
		s.keep()
	}
}

// keep writes the chat's and the plan's spend, for the next run.
func (s *spendMeter) keep() {
	for path, spent := range map[string]float64{chatSpendPath(s.chat): s.chatSpent, s.plan: s.planSpent} {
		if path != "" && spent > 0 {
			if err := writeState(path, []byte(strconv.FormatFloat(spent, 'f', -1, 64)), false); err != nil {
				s.tell("The cost could not be saved, so a later start counts too little: " + err.Error())
			}
		}
	}
	if path := modelSpendPath(s.chat); path != "" && len(s.models) > 0 {
		if data, err := json.Marshal(s.models); err == nil {
			_ = writeState(path, data, false)
		}
	}
}

// charged adds a cost to one model's share of this chat; s.mu is held.
func (s *spendMeter) charged(model string, cost float64) {
	if s.models == nil {
		s.models = map[string]float64{}
	}
	s.models[model] += cost
}

func modelSpendPath(session string) string {
	if session == "" {
		return ""
	}
	return strings.TrimSuffix(session, ".json") + ".costs"
}

func readModelSpend(session string) map[string]float64 {
	models := map[string]float64{}
	if data, err := os.ReadFile(modelSpendPath(session)); err == nil {
		_ = json.Unmarshal(data, &models)
	}
	return models
}

// byModel is what one model cost in this chat.
func (s *spendMeter) byModel(model string) float64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.models[model]
}

// ranked names the models this chat used, the dearest first.
func (s *spendMeter) ranked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.SortedFunc(maps.Keys(s.models), func(a, b string) int { return cmp.Compare(s.models[b], s.models[a]) })
}

// steps is how many whole notice amounts a spend holds.
func (s *spendMeter) steps(spent float64) int {
	if spendNotice <= 0 {
		return 0
	}
	return int(spent / float64(spendNotice))
}

// notice says once, at each amount the owner chose, what the chat has cost.
// It never stops anything.
func (s *spendMeter) notice() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.trouble) > 0 {
		first := s.trouble[0]
		s.trouble = s.trouble[1:]
		return first
	}
	if warning := s.nearLimit(); warning != "" {
		return warning
	}
	steps := s.steps(s.chatSpent)
	if steps == s.told {
		return ""
	}
	higher := steps > s.told
	s.told = steps
	if !higher {
		return ""
	}
	return fmt.Sprintf("This chat has cost %s so far · /usage shows each model", money(s.chatSpent))
}

// nearLimit says once when a chat or a plan passes 70% and 85% of the limit
// the owner set. It only tells; the limit itself still decides. s.mu is held.
func (s *spendMeter) nearLimit() string {
	for _, l := range []struct {
		which, key string
		spent      float64
		limit      int
	}{{"plan", s.plan, s.planSpent, spendLimitPlan}, {"chat", s.chat, s.chatSpent, spendLimitChat}} {
		if l.limit <= 0 || l.which == "plan" && l.key == "" {
			continue
		}
		for _, share := range []int{85, 70} {
			mark := fmt.Sprintf("%s|%d|%d", l.key, l.limit, share)
			if l.spent < float64(l.limit)*float64(share)/100 || l.spent >= float64(l.limit) || s.warned[mark] {
				continue
			}
			if s.warned == nil {
				s.warned = map[string]bool{}
			}
			// Passing 85 at once also counts as told about 70.
			for _, lower := range []int{70, 85} {
				if lower <= share {
					s.warned[fmt.Sprintf("%s|%d|%d", l.key, l.limit, lower)] = true
				}
			}
			return fmt.Sprintf("This %s has used %d%% of its %s limit (%s so far). At the limit it pauses and asks you · /settings", l.which, share, money(float64(l.limit)), money(l.spent))
		}
	}
	return ""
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

func (s *spendMeter) priceOf(model string) (modelPrice, bool) {
	price, ok := s.prices[model]
	if !ok {
		price, ok = s.backups[model]
	}
	return price, ok
}

// charge adds a call's cost to a chat and its plan; s.mu is held.
func (s *spendMeter) charge(chat, plan, model string, u provider.Usage) {
	var cost float64
	if u.Cost != nil {
		cost = *u.Cost
	} else if price, ok := s.priceOf(model); ok {
		cost = price.of(u)
		s.estimated = s.estimated || cost > 0
	} else if u.PromptTokens > 0 && (spendLimitChat > 0 || spendLimitPlan > 0) {
		s.tell(model + " gives no price, so its cost is not counted and your spending limit does not stop it.")
	}
	if cost <= 0 {
		return
	}
	s.dearest = max(s.dearest, cost)
	if chat == s.chat {
		s.chatSpent += cost
		s.charged(model, cost)
	} else {
		addSpend(chatSpendPath(chat), cost)
		if path := modelSpendPath(chat); path != "" {
			models := readModelSpend(chat)
			models[model] += cost
			if data, err := json.Marshal(models); err == nil {
				_ = writeState(path, data, false)
			}
		}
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

// turn lets agents that work at once call their models together while the limit
// is far, and one after another when the calls under way could pass it, so it
// is passed by one call at most.
// shortcut: judged by the dearest call so far; ask for each call's own price
// first if calls ever differ much in size.
func (s *spendMeter) turn(ctx context.Context) func() {
	if s == nil {
		return func() {}
	}
	for {
		s.mu.Lock()
		next := float64(s.flying+1) * s.dearest
		near := spendLimitChat > 0 && s.chatSpent+next > float64(spendLimitChat) ||
			spendLimitPlan > 0 && s.plan != "" && s.planSpent+next > float64(spendLimitPlan)
		if s.flying == 0 || !near || ctx.Err() != nil {
			break
		}
		if s.landed == nil {
			s.landed = make(chan struct{})
		}
		landed := s.landed
		s.mu.Unlock()
		select {
		case <-landed:
		case <-ctx.Done():
		}
	}
	s.flying++
	s.mu.Unlock()
	return sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.flying--
		if s.landed != nil {
			close(s.landed)
			s.landed = nil
		}
	})
}

// spendOK runs before each model call: over a limit, the work pauses.
func (m *model) spendOK() error {
	which, reason := m.spend.reached()
	if which == "" {
		if m.spend == nil {
			return nil
		}
		m.spend.mu.Lock()
		defer m.spend.mu.Unlock()
		if m.spend.short == "" {
			return nil
		}
		reason, m.spend.hit, m.spend.short = m.spend.short, m.spend.shortOf, ""
		return errors.New("Paused: " + reason + ". Go on, choose a new limit, or stop here.")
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
	if spent, limit := m.spend.nearer(); limit > 0 {
		return money(spent) + " / " + money(limit), m.spend.estimated
	} else if m.spend.chatSpent > 0 {
		return money(m.spend.chatSpent), m.spend.estimated
	}
	return "", false
}

// nearer is the limit the work reaches first, of the plan's and the chat's,
// with what is spent of it; s.mu is held.
func (s *spendMeter) nearer() (spent, limit float64) {
	chat, plan := float64(spendLimitChat), float64(spendLimitPlan)
	if s.plan == "" {
		plan = 0
	}
	if plan > 0 && (chat <= 0 || s.planSpent/plan >= s.chatSpent/chat) {
		return s.planSpent, plan
	}
	return s.chatSpent, max(0, chat)
}

// spendShare is how much of the owner's limit is spent, 0 when none is set.
func (m *model) spendShare() float64 {
	if m.spend == nil {
		return 0
	}
	m.spend.mu.Lock()
	defer m.spend.mu.Unlock()
	if spent, limit := m.spend.nearer(); limit > 0 {
		return spent / limit
	}
	return 0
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
	// Work that paused goes on as work, not as a message about it.
	work := m.working
	goOn := func(m *model) tea.Cmd {
		if work {
			if cmd := m.startWork(""); cmd != nil {
				return cmd
			}
		}
		return m.sendMessage("continue")
	}
	limit := *findSetting(key).value
	within := limit > 0 && spent < float64(limit)
	var items []menuItem
	if within {
		items = append(items, menuItem{label: fmt.Sprintf("Go on within the $%d limit", limit), detail: "the work pauses again if it is reached", pick: goOn})
	}
	for _, v := range []int{1, 2, 5, 10, 20, 50, 100, 200} {
		if float64(v) <= spent || within && v <= limit {
			continue
		}
		value := v
		items = append(items, menuItem{label: fmt.Sprintf("Continue with a $%d limit", v), pick: func(m *model) tea.Cmd {
			m.handleSettings([]string{"/settings", key, strconv.Itoa(value)})
			return goOn(m)
		}})
	}
	items = append(items,
		menuItem{label: "Continue with no limit", detail: "spend_limit_" + which + " 0", pick: func(m *model) tea.Cmd {
			m.handleSettings([]string{"/settings", key, "0"})
			return goOn(m)
		}},
		menuItem{label: "Stop here", detail: "nothing is lost; say continue to go on", pick: func(m *model) tea.Cmd { return nil }})
	title := fmt.Sprintf("This %s reached its spending limit (%s spent)", which, money(spent))
	if within {
		title = fmt.Sprintf("This %s may pass its spending limit (%s of $%d spent)", which, money(spent), limit)
	}
	m.openMenu(title, items).number = func(m *model, v int) tea.Cmd {
		m.handleSettings([]string{"/settings", key, strconv.Itoa(v)})
		return goOn(m)
	}
}

func (m *model) planSpendPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "spend")
}
