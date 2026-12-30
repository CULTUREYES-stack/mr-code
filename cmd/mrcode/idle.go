package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// idleSteps is how many steps in a row may change no file before Main is told.
var idleSteps = 25

// idleWatch counts one member's steps since a file last changed. Main hears the
// count and the last steps, and decides; nothing is stopped.
func (m *model) idleWatch(ctx context.Context, who string, about ...string) func(provider.ToolCall, error) {
	files := func() string {
		if m.project == nil {
			return ""
		}
		return m.project.Workspace(ctx)
	}
	since, commands, base := 0, false, ""
	var last []string
	return func(call provider.ToolCall, err error) {
		if idleSteps <= 0 {
			return
		}
		if (call.Name == "write_file" || call.Name == "edit_file") && err == nil {
			since, commands, base, last = 0, false, "", nil
			return
		}
		if !readTools[call.Name] {
			// What the first command changed cannot be told: the count starts
			// at the files as it left them.
			if commands = true; base == "" {
				since, base, last = 0, files(), nil
				return
			}
		}
		since++
		last = append(last, call.Name)
		if since%idleSteps != 0 {
			return
		}
		// A command can change files too: only what stayed the same since the
		// count before is told.
		// shortcut: a Coder building beside this one also counts as a change; compare its own files when that hides a real case.
		if commands {
			if now := files(); now != base {
				since, commands, base, last = 0, false, now, nil
				return
			}
		}
		m.lanes.say(agent.NotePrefix+fmt.Sprintf("%s: %d steps in a row changed no file. The last ones: %s.", who, since, strings.Join(last[max(0, len(last)-5):], ", ")), about...)
	}
}

// say gives Main's open turn a note while a lane works on.
func (s *laneSet) say(note string, about ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn == nil {
		return
	}
	select {
	case s.turn.steer <- note:
		if len(about) > 0 {
			if s.about == nil {
				s.about = map[string][]string{}
			}
			s.about[note] = about
		}
	default:
	}
}
