package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// LockRoom is why the work stops: the approved plan does not reach the model
// whole.
type LockRoom struct {
	Model string
	// Size is the plan with its rules and Room what the model's provider
	// declares for it, in bytes.
	Size, Room int
	// Refused: the provider said it is too much; how much would fit is not known.
	Refused bool
}

func (e *LockRoom) Error() string {
	const ask = " The plan is never cut. Which model with more room should do this? Choose it with /model or /team, or ask for a smaller plan."
	size := (e.Size + 1023) >> 10
	switch {
	case e.Refused:
		return fmt.Sprintf("%s says the work is too much for it, even with everything but the approved plan and the newest step left out. The plan with its rules is %d KB.", e.Model, size) + ask
	case e.Room > 0:
		return fmt.Sprintf("The approved plan does not fit %s: with its rules it is %d KB, and the model has room for %d KB. Nothing was sent.", e.Model, size, e.Room>>10) + ask
	}
	return "The approved plan was not whole in what " + e.Model + " was about to get, so nothing was sent. Start the work again with /work."
}

// lockFits checks the plan before a request goes out. room is what the
// provider declares, 0 when it does not.
func (a *Agent) lockFits(room int) error {
	if a.Lock == "" {
		return nil
	}
	if !strings.Contains(a.Instructions, a.Lock) {
		return &LockRoom{Model: a.Model}
	}
	if size := len(a.Instructions); room > 0 && size >= room {
		return &LockRoom{Model: a.Model, Size: size, Room: room}
	}
	return nil
}

// ofPlan names tasks together with their plan, so task 1 of a new plan never
// brings back task 1 of an old one.
func (a *Agent) ofPlan(tasks ...string) []string {
	var named []string
	for _, task := range tasks {
		if task != "" && task != provider.AboutAll && a.PlanID != "" {
			task = a.PlanID + "/" + task
		}
		named = append(named, task)
	}
	return named
}

// withHere places the turn's card before its words, or after a summary that
// already holds them.
func (a *Agent) withHere(messages []provider.Message) []provider.Message {
	if a.Here == "" {
		return messages
	}
	at := min(a.earlier, len(messages))
	if from := lastSummary(messages); len(messages) > 0 && messages[from].Summary {
		at = max(at, from+1)
	}
	card := provider.Message{Role: "user", Note: true, About: []string{provider.AboutAll}, Content: NotePrefix + a.Here}
	return slices.Insert(slices.Clone(messages), at, card)
}

// stillTrue leaves out what no longer holds: earlier turns' boards and
// corrections, all lists of servers but the newest, refused steps that went
// through later, and older copies of what was read or sent whole again. What it
// leaves out changes only between turns, so the provider's cache holds.
func stillTrue(messages []provider.Message, earlier int) []provider.Message {
	earlier = min(earlier, len(messages))
	starts := func(m provider.Message, words ...string) bool {
		return m.Note && !m.Summary && slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(m.Content, NotePrefix+w) })
	}
	servers := func(m provider.Message) bool {
		return starts(m, "Your MCP servers and plugins", "No MCP server is connected")
	}
	newest := 0
	done, results := map[string]int{}, map[string]provider.Message{}
	read := map[string]int{} // where each file, or part of one, was read last
	refused := func(m provider.Message) bool { return strings.HasPrefix(m.Content, "Tool error: ") }
	for _, m := range messages {
		if m.Role == "tool" {
			results[m.ToolCallID] = m
		}
	}
	whole := map[string]int{} // where each study, design or plan was sent whole last
	for i, m := range messages {
		if servers(m) {
			newest = i
		}
		for _, call := range m.ToolCalls {
			if result, ran := results[call.ID]; ran && i < earlier && !refused(result) {
				done[stepKey(call)] = i
				if longPiece(call) {
					whole[call.Name] = i
				}
				if key := readKey(call); key != "" {
					read[key] = i
				}
			}
		}
	}
	gone, again := map[string]bool{}, map[string]bool{}
	var kept []provider.Message
	part := "" // a note left out still says which task the steps after it are of
	for i, m := range messages {
		if m.Part != "" {
			part = m.Part
		}
		switch {
		case servers(m):
			if i != newest {
				continue
			}
		case i >= earlier:
		case m.Passing || m.Rejected || starts(m, "Recorded proof:", "Every check passed, together"):
			continue
		case m.Role == "tool" && gone[m.ToolCallID]:
			continue
		case len(m.ToolCalls) > 0 && !slices.ContainsFunc(m.ToolCalls, func(call provider.ToolCall) bool {
			result, ran := results[call.ID]
			return !ran || result.Owner || result.Execution != nil || !refused(result) || done[stepKey(call)] <= i
		}):
			for _, call := range m.ToolCalls {
				gone[call.ID] = true
			}
			continue
		case m.Role == "tool" && again[m.ToolCallID] && !m.Owner && !refused(m) && len(m.Content) > len(readAgain):
			m.Content, m.Images = readAgain, nil
		}
		if i < earlier && slices.ContainsFunc(m.ToolCalls, func(call provider.ToolCall) bool { return whole[call.Name] > i && longPiece(call) }) {
			m.ToolCalls = slices.Clone(m.ToolCalls)
			if m.Replay != nil && !m.Replay.Beside {
				m.Replay = nil // it stands in place of the message, the old copy with it
			}
			for j, call := range m.ToolCalls {
				if whole[call.Name] > i && longPiece(call) {
					m.ToolCalls[j].Arguments = json.RawMessage(sentAgain)
				}
			}
		}
		for _, call := range m.ToolCalls {
			key := readKey(call)
			again[call.ID] = key != "" && read[key] > i
		}
		if part != "" {
			m.Part, part = part, ""
		}
		kept = append(kept, m)
	}
	return kept
}

const readAgain = "[Read again later; the newer copy is below.]"

// sentAgain stands for a study, design or plan sent whole again later.
const sentAgain = `{"why":"[Sent whole again later; the newer copy is below.]"}`

// longPiece is a call that carries a whole study, design or plan.
func longPiece(call provider.ToolCall) bool {
	piece, ok := strings.CutPrefix(call.Name, "propose_")
	if !ok || len(call.Arguments) <= 4<<10 {
		return false
	}
	var sent map[string]json.RawMessage
	return json.Unmarshal(call.Arguments, &sent) == nil && max(len(sent[piece]), len(sent["text"])) > 4<<10
}

// readKey names what a call read: a file, or one part of it.
func readKey(call provider.ToolCall) string {
	if call.Name != "read_file" {
		return ""
	}
	var on struct {
		Path          string
		Offset, Limit int
		Byte          int `json:"byte_offset"`
	}
	if json.Unmarshal(call.Arguments, &on) != nil || on.Path == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d:%d:%d", on.Path, on.Offset, on.Limit, on.Byte)
}

// stepKey names a step: a file's by its path, a study, design or plan by its
// tool, and any other by all it was given. An edit is also named by what it
// puts in: another edit of the same file does not settle it.
func stepKey(call provider.ToolCall) string {
	var on struct{ Path, New string }
	_ = json.Unmarshal(call.Arguments, &on)
	if on.Path == "" && !strings.HasPrefix(call.Name, "propose_") {
		on.Path = string(call.Arguments)
	}
	return call.Name + " " + on.Path + "\x00" + on.New
}

const otherParts = NotePrefix + "Steps of other tasks and of the planning are left out here. They are saved, and search_conversation finds them."

// onlyThisPart keeps the owner's words, the answers to them, the summary and
// the steps of the task the work is on now. A call and its results go or stay
// together, and what is kept changes only when the task does.
func onlyThisPart(messages []provider.Message) []provider.Message {
	now := ""
	for i := len(messages) - 1; i >= 0 && now == ""; i-- {
		now = messages[i].Part
	}
	if now == "" {
		return messages
	}
	// A step in which the owner answered or wrote stays with its call, and so
	// does an answer about this task that came during another.
	about := func(m provider.Message) bool {
		return slices.Contains(m.About, now) || slices.Contains(m.About, provider.AboutAll)
	}
	answered := map[string]bool{}
	for _, message := range messages {
		if message.Owner || about(message) {
			answered[message.ToolCallID] = true
		}
	}
	owners := func(calls []provider.ToolCall) bool {
		return slices.ContainsFunc(calls, func(c provider.ToolCall) bool { return answered[c.ID] || c.Name == "ask_owner" })
	}
	stays := false // the step whose results come now
	var kept []provider.Message
	part, told := "", false
	for _, message := range messages {
		if message.Part != "" {
			part = message.Part
		}
		if message.Role == "assistant" {
			stays = owners(message.ToolCalls)
		}
		words := stays && message.Role != "user" || message.Role == "user" && !message.Note || message.Role == "assistant" && len(message.ToolCalls) == 0 && !message.Rejected
		if part == now || message.Summary || words || message.Role == "user" && about(message) {
			kept = append(kept, message)
		} else if !told {
			told = true
			kept = append(kept, provider.Message{Role: "user", Note: true, Content: otherParts})
		}
	}
	return kept
}

// sentOf is what a request holds of a conversation. What came before the
// newest summary is in the summary.
func (a *Agent) sentOf(messages []provider.Message) []provider.Message {
	sent := stillTrue(a.withHere(messages), a.earlier)
	sent = sent[lastSummary(sent):]
	if a.Part != nil {
		sent = onlyThisPart(sent)
	}
	return a.withOpened(messages, sent)
}

const openedSkills = NotePrefix + "Skills you opened earlier, still yours:"

// withOpened puts back the skills opened in what sent leaves out, the newest
// first, in the room of one result. Those with no room are named.
func (a *Agent) withOpened(all, sent []provider.Message) []provider.Message {
	there, results := map[string]bool{}, map[string]string{}
	for _, m := range sent {
		if m.Role == "tool" {
			there[m.ToolCallID] = true
		}
	}
	for _, m := range all {
		if m.Role == "tool" {
			results[m.ToolCallID] = m.Content
		}
	}
	seen := map[string]bool{}
	var bodies, names []string
	room := a.resultRoom()
	for i := len(all) - 1; i >= 0; i-- {
		for _, call := range slices.Backward(all[i].ToolCalls) {
			var on struct{ Name, File string }
			body := results[call.ID]
			if call.Name != "use_skill" || json.Unmarshal(call.Arguments, &on) != nil || on.Name == "" || !strings.HasPrefix(body, "Skill "+on.Name+" ") {
				continue
			}
			key := strings.TrimSpace(on.Name + " " + on.File)
			if seen[key] {
				continue
			}
			if seen[key] = true; there[call.ID] {
				continue
			}
			if len(body) > room {
				names = append(names, key)
				continue
			}
			room -= len(body)
			bodies = append(bodies, body)
		}
	}
	if len(bodies)+len(names) == 0 {
		return sent
	}
	note := openedSkills + "\n\n" + strings.Join(bodies, "\n\n")
	if len(names) > 0 {
		note += "\n\nOpened before too, load again with use_skill: " + strings.Join(names, ", ")
	}
	at := 0
	if len(sent) > 0 && sent[0].Summary {
		at = 1
	}
	return slices.Insert(slices.Clone(sent), at, provider.Message{Role: "user", Note: true, About: []string{provider.AboutAll}, Content: note})
}

// linesAsked is the part of a file batch_read was asked for: src/app.js:120-260.
var linesAsked = regexp.MustCompile(`:\d+(-\d*)?$`)

// fitsNow is what fits the files a round was on and the model does not have.
// shortcut: files a shell command touches are not seen, read them from the
// command when that turns out to matter.
func (a *Agent) fitsNow(messages []provider.Message, calls []provider.ToolCall) string {
	if a.Fits == nil {
		return ""
	}
	var paths []string
	for _, call := range calls {
		var on struct {
			Path  string
			Paths []string
		}
		switch call.Name {
		case "read_file", "batch_read", "write_file", "edit_file":
			if json.Unmarshal(call.Arguments, &on) == nil {
				for _, path := range append(on.Paths, on.Path) {
					paths = append(paths, linesAsked.ReplaceAllString(path, ""))
				}
			}
		}
	}
	var fits []string
	var sent []provider.Message
	for _, path := range paths {
		if path == "" {
			continue
		}
		if sent == nil {
			sent = a.sentOf(messages)
		}
		fits = append(fits, a.Fits(path, func(words string) bool {
			return slices.ContainsFunc(fits, func(f string) bool { return strings.Contains(f, words) }) ||
				slices.ContainsFunc(sent, func(m provider.Message) bool { return m.Role != "assistant" && strings.Contains(m.Content, words) })
		})...)
	}
	return strings.Join(fits, "\n")
}
