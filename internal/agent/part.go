package agent

import (
	"fmt"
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
