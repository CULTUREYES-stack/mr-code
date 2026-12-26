package agent

import (
	"fmt"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// LockRoom is why the work stops before a request: the approved plan would not
// reach the model whole.
type LockRoom struct {
	Model      string
	Size, Room int
}

func (e *LockRoom) Error() string {
	if e.Room == 0 {
		return "The approved plan was not whole in what " + e.Model + " was about to get, so nothing was sent. Start the work again with /work."
	}
	return fmt.Sprintf("The approved plan does not fit %s: with its rules it is %d KB, and the model has room for %d KB. It is never cut, so nothing was sent. Which model with more room should do this? Choose it with /model or /team, or ask for a smaller plan.", e.Model, (e.Size+1023)>>10, e.Room>>10)
}

// lockFits checks a request before it goes out. A quarter of the room stays
// free for the task and the answer.
func (a *Agent) lockFits(room int) error {
	if a.Lock == "" {
		return nil
	}
	if !strings.Contains(a.Instructions, a.Lock) {
		return &LockRoom{Model: a.Model}
	}
	if size := len(a.Instructions); room > 0 && size > room/4*3 {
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
	var kept []provider.Message
	part, told := "", false
	for _, message := range messages {
		if message.Part != "" {
			part = message.Part
		}
		words := message.Role == "user" && !message.Note || message.Role == "assistant" && len(message.ToolCalls) == 0 && !message.Rejected
		if part == now || message.Summary || words {
			kept = append(kept, message)
		} else if !told {
			told = true
			kept = append(kept, provider.Message{Role: "user", Note: true, Content: otherParts})
		}
	}
	return kept
}
