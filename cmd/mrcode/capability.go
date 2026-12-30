package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

const (
	recentSteps    = 50
	recentHandoffs = 10
	// In real work one check in five fails the first time and almost no step
	// is lost, so only clearly more than that changes the way of working.
	manyLost   = 3
	manyFailed = 2
)

// modelRecord is what one model has shown in one role at one provider, in
// every project: counts only, never words of the work. A provider that failed
// or was busy is counted apart: that says nothing of the model.
type modelRecord struct {
	Role, Place, Model string
	Answers, Calls     int
	Thought, Largest   int            `json:",omitempty"`
	Longest            int            `json:",omitempty"` // the longest reply, in tokens
	Room               int            `json:",omitempty"` // what it held when it said it was full, in bytes
	TokenBytes         float64        `json:",omitempty"` // bytes a token, by its provider's count
	AtOnce, Cached     bool           `json:",omitempty"` // several calls in one reply; a price for text sent before
	Failed             map[string]int `json:",omitempty"` // calls with no answer, by what stopped them
	ServedBy, Reported map[string]int `json:",omitempty"`
	// Steps and Handoffs are the newest ones, oldest first: "." worked, "x"
	// lost or failed its check, "o" went round in circles, "c" cut off.
	Steps, Handoffs string `json:",omitempty"`
	Last            string `json:",omitempty"`
}

func (r modelRecord) lost() int   { return len(r.Steps) - strings.Count(r.Steps, ".") }
func (r modelRecord) failed() int { return strings.Count(r.Handoffs, "x") }

func (r modelRecord) losesSteps() bool { return r.lost() >= manyLost && r.lost()*20 >= len(r.Steps) }
func (r modelRecord) failsChecks() bool {
	return r.failed() >= manyFailed && r.failed()*2 >= len(r.Handoffs)
}

func newest(marks, mark string, keep int) string {
	marks += mark
	return marks[max(0, len(marks)-keep):]
}

// modelRecords is the one file of them, shared by every window.
type modelRecords struct {
	mu      sync.Mutex
	path    string
	list    map[string]*modelRecord
	waiting []func(map[string]*modelRecord)
	served  map[string]string // who answered last in this window, by role
}

func recordKey(role, place, model string) string {
	return strings.Join([]string{role, place, model}, "\x00")
}

func openModelRecords() *modelRecords {
	records := &modelRecords{list: map[string]*modelRecord{}, served: map[string]string{}}
	if settingsPath() != "" {
		records.path = filepath.Join(filepath.Dir(settingsPath()), "models.json")
		records.list = records.read()
	}
	return records
}

func (r *modelRecords) read() map[string]*modelRecord {
	list := map[string]*modelRecord{}
	var saved []*modelRecord
	if data, err := os.ReadFile(r.path); err == nil && json.Unmarshal(data, &saved) == nil {
		for _, record := range saved {
			if record != nil {
				list[recordKey(record.Role, record.Place, record.Model)] = record
			}
		}
	}
	return list
}

// change applies one observation to the file as it is now. While another
// window writes, it waits for the next one.
func (r *modelRecords) change(role, place, model string, with func(*modelRecord)) {
	if r == nil || model == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	apply := func(list map[string]*modelRecord) {
		key := recordKey(role, place, model)
		if list[key] == nil {
			list[key] = &modelRecord{Role: role, Place: place, Model: model}
		}
		list[key].Last = time.Now().UTC().Format("2006-01-02")
		with(list[key])
	}
	apply(r.list)
	if r.path == "" {
		return
	}
	r.waiting = append(r.waiting, apply)
	if os.MkdirAll(filepath.Dir(r.path), 0700) != nil {
		return
	}
	lock, err := os.OpenFile(r.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return
	}
	defer tools.UnlockFile(lock)
	if tools.LockFile(lock.Fd()) != nil {
		return
	}
	list := r.read()
	for _, apply := range r.waiting {
		apply(list)
	}
	saved := make([]*modelRecord, 0, len(list))
	for _, record := range list {
		saved = append(saved, record)
	}
	slices.SortFunc(saved, func(a, b *modelRecord) int {
		return strings.Compare(recordKey(a.Role, a.Place, a.Model), recordKey(b.Role, b.Place, b.Model))
	})
	data, err := json.MarshalIndent(saved, "", "  ")
	if err == nil && writeState(r.path, append(data, '\n'), false) == nil {
		r.list, r.waiting = list, nil
	}
}

func (r *modelRecords) of(role, place, model string) modelRecord {
	if r == nil {
		return modelRecord{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if record := r.list[recordKey(role, place, model)]; record != nil {
		// Its lists go on changing; whoever reads gets their own.
		own := *record
		own.Failed, own.ServedBy, own.Reported = maps.Clone(record.Failed), maps.Clone(record.ServedBy), maps.Clone(record.Reported)
		return own
	}
	return modelRecord{}
}

// usedTools reports a model seen calling tools there, in any role.
func (r *modelRecords) usedTools(place, model string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, record := range r.list {
		if record.Place == place && record.Model == model && record.Calls > 0 {
			return true
		}
	}
	return false
}

// rememberRooms keeps what a model said it holds, where its provider's list
// does not say it, from one day to the next.
func (m *model) rememberRooms() {
	m.seen.mu.Lock()
	for _, record := range m.seen.list {
		agent.Weigh(record.Model, record.TokenBytes)
		if record.Room > 0 && record.Place == m.placeOf(record.Model) {
			agent.LearnRoom(record.Model, record.Room)
		}
	}
	m.seen.mu.Unlock()
	agent.OnLearned = func(model string, bytes int) {
		m.seen.change("Main", m.placeOf(model), model, func(record *modelRecord) { record.Room = bytes })
	}
}

// placeOf is the provider a member is called at.
func (m *model) placeOf(id string) string {
	if place, ok := m.teamPlaces[id]; ok {
		return place.BaseURL
	}
	return m.baseURL
}

// heardReply logs how a reply ended and adds it to its model's record.
func (m *model) heardReply(r agent.ReplyEnd) {
	logReply(r)
	if errors.Is(r.Err, context.Canceled) {
		return
	}
	role, place, id := r.Role, m.placeOf(r.Model), r.Model
	if role == "" {
		role = "Main"
	}
	if r.StoodIn != nil {
		place, id = r.StoodIn.Place, r.StoodIn.Model
	}
	m.seen.change(role, place, id, func(record *modelRecord) {
		count := func(to *map[string]int, name string) {
			if name == "" {
				return
			}
			if *to == nil {
				*to = map[string]int{}
			}
			(*to)[name]++
		}
		if why := noAnswer(r); why != "" {
			count(&record.Failed, why)
			return
		}
		record.Answers++
		if r.TokenBytes > 0 {
			record.TokenBytes = r.TokenBytes
		}
		record.Calls += r.Calls
		if r.Thinking > 0 {
			record.Thought++
		}
		record.Largest = max(record.Largest, r.Usage.PromptTokens)
		record.Longest = max(record.Longest, r.Usage.CompletionTokens)
		record.AtOnce = record.AtOnce || r.Calls > 1
		record.Cached = record.Cached || r.Usage.CachedTokens > 0
		mark := "."
		switch {
		case r.Finish == "stopped: repeating":
			mark = "o"
		case r.Finish == "length":
			mark = "c"
		case r.Lost:
			mark = "x"
		}
		record.Steps = newest(record.Steps, mark, recentSteps)
		if r.StoodIn == nil {
			count(&record.ServedBy, r.ServedBy)
		}
		count(&record.Reported, r.Reported)
	})
	if m.seen != nil && r.Err == nil {
		m.seen.mu.Lock()
		m.seen.served[role] = servedLine(r, place)
		m.seen.mu.Unlock()
	}
}

// noAnswer names what stopped a call that brought no answer, so that a busy
// provider or an empty balance is never held against the model.
func noAnswer(r agent.ReplyEnd) string {
	if r.Finish == "content_filter" {
		return "refused by its policy"
	}
	if r.Err == nil {
		return ""
	}
	var busy *provider.Busy
	code := 0
	if _, after, ok := strings.Cut(r.Err.Error(), "provider returned HTTP "); ok {
		_, _ = fmt.Sscanf(after, "%d", &code)
	}
	switch {
	case code == 402:
		return "out of credit"
	case code == 401 || code == 403:
		return "not allowed"
	case code == 404:
		return "not offered"
	case code == 429 || errors.As(r.Err, &busy):
		return "busy or at its limit"
	case code >= 400 && code < 500:
		return "request refused"
	}
	return "network or provider error"
}

// servedLine is who really answered, beside the model that was asked.
func servedLine(r agent.ReplyEnd, place string) string {
	line := r.Model
	if r.StoodIn != nil {
		line += " · " + r.StoodIn.Model + " stood in"
	}
	if r.Reported != "" && r.Reported != r.Model {
		line += " · answered as " + r.Reported
	}
	if r.ServedBy != "" {
		line += " · served by " + r.ServedBy
	} else if place != "" {
		line += " · from " + hostOf(place)
	}
	return line
}

// builderNow is who builds, for the screens: a backup that stood in shows,
// the company behind it is in the log and in /team.
func (m *model) builderNow() string {
	parts := strings.Split(m.builderServed(), " · ")
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool {
		return strings.HasPrefix(part, "answered as ") || strings.HasPrefix(part, "served by ") || strings.HasPrefix(part, "from ")
	}), " · ")
}

// builderServed is who answered last for the one who builds.
func (m *model) builderServed() string {
	if m.seen == nil {
		return ""
	}
	role := "Coder"
	if m.coderModel == "" {
		role = "Main"
	}
	m.seen.mu.Lock()
	defer m.seen.mu.Unlock()
	if m.seen.served[role] == "" {
		return ""
	}
	return role + ": " + m.seen.served[role]
}

// sawHandoff records whether what a Coder built passed the plan's own check,
// and logs which model really built that task.
func (m *model) sawHandoff(task, id string, passed bool) {
	mark := "x"
	if passed {
		mark = "."
	}
	logEvent("built", fmt.Sprintf("task=%s passed=%t asked=%s %s", task, passed, id, m.builderServed()), nil)
	m.seen.change("Coder", m.placeOf(id), id, func(record *modelRecord) {
		record.Handoffs = newest(record.Handoffs, mark, recentHandoffs)
	})
}

// capability is what is known of one member: what its provider's list says,
// what it has shown, and what nobody knows.
type capability struct {
	role, id string
	says     backupModel
	seen     modelRecord
	noTools  bool
}

func (m *model) capabilityOf(role, id string) capability {
	c := capability{role: role, id: id, says: m.teamPlaces[id], seen: m.seen.of(role, m.placeOf(id), id)}
	if c.says.BaseURL == "" || c.says.BaseURL == m.baseURL {
		if i := slices.IndexFunc(m.modelCatalog, func(entry openai.Model) bool { return entry.ID == id }); i >= 0 {
			entry := m.modelCatalog[i]
			c.says = backupModel{In: entry.Pricing.Prompt, MaxOutput: entry.MaxOutput, Context: entry.ContextLength, Supports: entry.Supports, Inputs: entry.Architecture.InputModalities}
			c.says.Efforts, c.says.Thinks = ownThinking(entry)
		}
	}
	// What was seen working outweighs a list that leaves it out.
	c.noTools = listedWithoutTools(c.says.Supports) && !m.seen.usedTools(m.placeOf(id), id)
	return c
}

func (c capability) takes(names ...string) bool {
	return slices.ContainsFunc(c.says.Supports, func(entry string) bool {
		return slices.ContainsFunc(names, func(name string) bool { return strings.Contains(entry, name) })
	})
}

// shown is what the model has shown lately, in one line.
func (c capability) shown() string {
	if c.noTools {
		return "its provider lists it without tools; " + c.atWork()
	}
	return c.atWork()
}

func (c capability) atWork() string {
	if c.seen.Answers == 0 && c.seen.Handoffs == "" {
		return "not seen at work yet"
	}
	line := fmt.Sprintf("%d of its last %d steps lost", c.seen.lost(), len(c.seen.Steps))
	if c.seen.Handoffs != "" {
		line += fmt.Sprintf(", %d of its last %d tasks failed their check", c.seen.failed(), len(c.seen.Handoffs))
	}
	return line
}

// lines are the whole record: said, seen and not known, never mixed.
func (c capability) lines() []string {
	var says, unknown []string
	if c.says.Context > 0 {
		says = append(says, fmt.Sprintf("%d tokens of memory", c.says.Context))
	} else {
		unknown = append(unknown, "its memory")
	}
	if c.says.MaxOutput > 0 {
		says = append(says, fmt.Sprintf("replies of up to %d tokens", c.says.MaxOutput))
	} else {
		unknown = append(unknown, "its longest reply")
	}
	if c.says.In != "" {
		says = append(says, "its price")
	} else {
		unknown = append(unknown, "its price")
	}
	declared := func(name string, known, has, seen bool) {
		switch {
		case known && has:
			says = append(says, name)
		case known:
			says = append(says, "no "+name)
		case !seen:
			unknown = append(unknown, name)
		}
	}
	listed := len(c.says.Supports) > 0
	declared("tools", listed, c.takes("tool"), c.seen.Calls > 0)
	declared("several tools at once", listed && c.takes("parallel_tool_calls"), true, c.seen.AtOnce)
	declared("thinking", listed, c.takes("reasoning", "thinking", "effort"), c.seen.Thought > 0)
	declared("pictures", len(c.says.Inputs) > 0, slices.Contains(c.says.Inputs, "image"), false)
	out := []string{"Its provider says: " + strings.Join(says, ", ")}
	if len(says) == 0 {
		out = []string{"Its provider says nothing of it."}
	}
	seen := "Seen: " + c.atWork()
	if c.seen.Answers > 0 {
		seen += fmt.Sprintf(", over %d answers", c.seen.Answers)
	}
	if c.seen.Largest > 0 {
		seen += fmt.Sprintf(", largest conversation %d tokens", c.seen.Largest)
	}
	if c.seen.Longest > 0 {
		seen += fmt.Sprintf(", longest reply %d tokens", c.seen.Longest)
	}
	if c.seen.AtOnce {
		seen += ", uses several tools at once"
	} else if c.seen.Calls > 0 {
		seen += ", uses tools"
	}
	if c.seen.Cached {
		seen += ", pays less for text sent before"
	} else {
		unknown = append(unknown, "a lower price for text sent before")
	}
	if c.seen.Thought > 0 {
		seen += ", thinks"
	}
	out = append(out, seen)
	if len(c.seen.ServedBy) > 0 {
		out = append(out, "Served by: "+strings.Join(byCount(c.seen.ServedBy), ", "))
	} else {
		unknown = append(unknown, "who serves it")
	}
	if len(c.seen.Reported) > 0 {
		out = append(out, "Answered as: "+strings.Join(byCount(c.seen.Reported), ", "))
	}
	if len(c.seen.Failed) > 0 {
		var why []string
		for _, name := range byCount(c.seen.Failed) {
			why = append(why, fmt.Sprintf("%s %d", name, c.seen.Failed[name]))
		}
		out = append(out, "Calls with no answer, not held against the model: "+strings.Join(why, ", "))
	}
	if len(unknown) > 0 {
		out = append(out, "Not known: "+strings.Join(unknown, ", "))
	}
	return out
}

func byCount(counts map[string]int) []string {
	var names []string
	for name := range counts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	return names
}

// team is every member with what is known of it, Main first.
func (m *model) team() []capability {
	out := []capability{m.capabilityOf("Main", m.modelName)}
	if m.coderModel != "" {
		out = append(out, m.capabilityOf("Coder", m.coderModel))
	}
	for _, id := range m.judgeModels {
		out = append(out, m.capabilityOf("Advisor", id))
	}
	return out
}

// teamRecord is the whole record of every member, for /team.
func (m *model) teamRecord() string {
	var out []string
	for _, c := range m.team() {
		out = append(out, "**"+c.role+"** "+m.memberLabel(c.id)+"\n- "+strings.Join(c.lines(), "\n- "))
	}
	return strings.Join(out, "\n\n")
}

// teamMethod fits Main's way of handing over to what the team has shown. It
// holds no numbers, so the instructions stay the same from turn to turn. The
// model, the checks and the requirements never change with it.
func (m *model) teamMethod() string {
	var lines []string
	for _, way := range m.teamWays() {
		lines = append(lines, way.told)
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\nHow this team works best\n- " + strings.Join(lines, "\n- ") + "\n- The requirements and the checks stay exactly the same."
}

// smallRoom is the room, in tokens, under which a few whole files fill a model.
const smallRoom = 64000

// teamWay is one way the work is fitted to the team: what Main is told, and
// the same for the owner's card.
type teamWay struct{ told, shown string }

func (m *model) teamWays() (ways []teamWay) {
	main := m.capabilityOf("Main", m.modelName)
	if main.seen.losesSteps() {
		ways = append(ways, teamWay{"Send one whole tool call at a time.", "Main sends one tool call at a time: it lost steps lately."})
	}
	if len(main.says.Inputs) > 0 && !slices.Contains(main.says.Inputs, "image") {
		ways = append(ways, teamWay{"You take no pictures: read what a screen shows as text, and ask the owner what only a look can tell.", "Main takes no pictures: it reads what a screen shows as text."})
	}
	if main.says.Context > 0 && main.says.Context < smallRoom {
		ways = append(ways, teamWay{"You hold little at once: read the part of a file you need, not the whole.", "Main reads files in parts: it holds little at once."})
	}
	coder := m.builder()
	if m.coderModel != "" && coder.struggles() {
		ways = append(ways, teamWay{"Hand the Coder one small step at a time, with the exact files and lines, and look at the result before the next.", "The Coder gets one small step at a time: it lost steps or failed checks lately. The checks stay the same."})
	}
	if m.coderModel != "" && coder.says.Context > 0 && main.says.Context > coder.says.Context {
		ways = append(ways, teamWay{"Give the Coder only the files and lines it needs.", "The Coder gets only the files and lines it needs: it holds less than Main."})
	}
	return ways
}

// coderMethod is the same for the Coder itself.
func (m *model) coderMethod(id string) string {
	if !m.capabilityOf("Coder", id).seen.losesSteps() {
		return ""
	}
	return "\n- Send one whole tool call in each reply, with a small change in it."
}

// sayNoTools tells the owner once when Main's model is listed without tools.
func (m *model) sayNoTools(model string) {
	if m.capabilityOf("Main", model).noTools && m.toldNoTools != model {
		m.toldNoTools = model
		m.say(model + " takes no tools, as its provider lists it: it can talk, and may not be able to read or change files. /model chooses another.")
	}
}
