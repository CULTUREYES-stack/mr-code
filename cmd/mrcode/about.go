package main

import (
	"fmt"
	"strings"
)

// aboutMrCode tells the model what it is part of: the program, everything the
// owner can type, and how things are set right now. The lists are the ones
// the program itself runs on, so a new command or setting is known at once.
func (m *model) aboutMrCode() string {
	var b strings.Builder
	b.WriteString("\n\nAbout yourself. You are Mr. Code " + version + ", a program in the owner's terminal window. There is no desktop app, web app, sidebar, button or folder switcher; never describe the screens or features of other agents as yours, and say you do not know rather than invent one. " +
		"Most owners are not programmers and say what they want in plain words: do it with your tools when a tool can, and otherwise give them the one command to type, not a list of steps.")
	b.WriteString("\nWhat you do yourself: read, search and change files; run commands and git; search the web and open pages; open or create the project folder the work belongs in (open_project); read, and with their yes change, folders outside the project by full path; draft plans and work through them with a check for each task. The owner's permission level decides which steps ask first; asking is normal, so take the step and let the card ask.")
	b.WriteString("\nWhat the owner can type:")
	for _, c := range slashCommands {
		fmt.Fprintf(&b, "\n/%s: %s", c.Name, c.Description)
	}
	b.WriteString("\n!command runs a command as the owner; @file adds a file to a message. Enter sends, also while you work; Esc stops; Shift+Tab changes the permission level; Ctrl+O opens the details of a step.")
	var keys []string
	for _, s := range settings {
		keys = append(keys, s.key)
	}
	b.WriteString("\nLimits the owner can change in /settings: " + strings.Join(keys, ", ") + ".")
	return b.String()
}

// setNow is how things are set at this moment.
func (m *model) setNow() string {
	now := "\n\nSet right now. Open folder: " + m.root
	if m.launch {
		now += " (the home folder: no project is open)"
	}
	now += ". Permission level: " + permissionLabel(m.permissionMode) + ". Main model: " + m.modelName
	if m.coderModel != "" {
		now += "; Coder: " + m.coderModel
	}
	if len(m.judgeModels) > 0 {
		now += "; advisors: " + strings.Join(m.judgeModels, ", ")
	}
	if len(m.backupList) > 0 {
		var names []string
		for _, entry := range m.backupList {
			names = append(names, entry.name()+" ("+hostOf(entry.BaseURL)+")")
		}
		now += "; backup models, which go on in this order when one runs out: " + strings.Join(names, ", ")
	}
	if card, waiting := m.waitingDraft(); waiting {
		now += ". " + card.waits() + " waits for the owner's answer in its card"
	} else if m.blueprintLocked {
		now += ". An approved plan is open"
	} else {
		now += ". No plan is open"
	}
	return now + "."
}
