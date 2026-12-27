package daemon

import (
	"encoding/json"
	"sort"
)

// session is one Mr. Code window on the phone link: what it mirrors and the
// card it waits on. Every field is guarded by Daemon.mu.
type session struct {
	id      string
	seq     int
	bridge  *bridgeConn
	project string

	status   string
	busy     bool
	task     Task
	back     Back
	commands []Command
	// facts: Mr. Code's header and footer as the window last sent them
	facts  json.RawMessage
	blocks []Block
	ask    *Ask
}

// SessionInfo is one line of the phone's session list.
type SessionInfo struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Pill    string `json:"pill"`
	Busy    bool   `json:"busy"`
	Waiting bool   `json:"waiting"`
	Task    Task   `json:"task"`
}

// waits says a card needs the owner's answer: a list or a card that is only
// open waits for nobody.
func (s *session) waits() bool {
	return s.ask != nil && (!s.ask.Lasting || s.ask.Kind == "plan")
}

// sessionListLocked lists the sessions in the order their windows joined.
func (d *Daemon) sessionListLocked() []SessionInfo {
	list := make([]*session, 0, len(d.sessions))
	for _, s := range d.sessions {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].seq < list[j].seq })
	out := make([]SessionInfo, 0, len(list))
	for _, s := range list {
		out = append(out, SessionInfo{
			ID:      s.id,
			Project: s.project,
			Pill:    Pill(s.status, s.busy, true),
			Busy:    s.busy,
			Waiting: s.waits(),
			Task:    s.task,
		})
	}
	return out
}
