package main

import (
	"slices"
	"strings"
)

// ownGuide is told to whoever talks with the owner, and to nobody else.
const ownGuide = "\n- Your guide is the skill " + aboutSelf + ": commands, settings, limits, how you work."

// aboutMrCode is who Main is and where things are kept. The other roles get a
// card of their own in its place (asRole), so none is told of a tool it lacks.
func (m *model) aboutMrCode() string {
	return "\n\nWho you are" +
		"\n- Mr. Code " + version + ", a program in the owner's terminal, made by Mohamed Al Hajeri, CULTUREYES." +
		"\n- The owner says what they want, in plain words. You do it with your tools." +
		"\n- You read and change files, run commands, search the web, use a browser, open the app being built and, with their yes, use this computer's screen and apps." +
		"\n- The permission level decides what asks first. Take the step; the card asks, except where a tool says to ask in words." +
		"\n- What you skipped, did not try, or found and did not repair: say it, and why, also when nobody is there to answer." +
		ownGuide +
		"\n- use_skill search finds everything you have: skills, tools, servers." +
		"\n- A key or a password comes through ask_secret only." +
		"\n\nWhere things are kept" +
		"\n- For every project: the owner's instructions (save_general_rule)." +
		"\n- For this project: MRCODE.md, above the record. The program writes the record." +
		"\n- Files of other agents (AGENTS.md, CLAUDE.md, GEMINI.md): notes to read." +
		"\n- Earlier talks: search_conversation."
}

// setNow is how things are set at this moment.
func (m *model) setNow() string {
	now := "Here\n- Open folder: " + m.root
	if m.launch {
		now += " (the home folder: no project is open)"
	}
	if m.copyOf != "" {
		now += " (a separate copy of " + m.copyOf + ": /worktree back brings its changes there)"
	}
	now += ".\n- Permission level: " + permissionLabel(m.permissionMode) + ".\n- Main model: " + m.modelName
	if m.coderModel != "" {
		now += "; Coder: " + m.coderModel
	}
	if len(m.judgeModels) > 0 {
		now += "; advisors: " + strings.Join(m.judgeModels, ", ")
	}
	if backupsOn(m.backupList) > 0 {
		var names []string
		for _, entry := range m.backupList {
			if len(entry.members()) > 0 {
				names = append(names, entry.name()+" ("+hostOf(entry.BaseURL)+")")
			}
		}
		now += "; backup models, which go on in this order when one runs out: " + strings.Join(names, ", ")
	}
	if card, waiting := m.waitingDraft(); waiting {
		now += ".\n- " + card.waits() + " waits for the owner's yes"
	} else if m.blueprintLocked {
		now += ".\n- An approved plan is open"
	} else {
		now += ".\n- No plan is open"
	}
	return now + "."
}

// projectLine is what kind of project this is and what it is made of, in one
// line, for every turn and every Coder.
func (m *model) projectLine() string {
	if m.launch || m.root == "" {
		return ""
	}
	var parts []string
	if kind := m.projectKind(); kind != "" {
		parts = append(parts, kind)
	}
	for _, fact := range readProjectFacts(m.root) {
		switch {
		case slices.Contains(factOrder, fact.What), strings.HasPrefix(fact.What, "Read partially"):
			parts = append(parts, fact.What)
		case fact.What == "Not read":
			// Folders such as .git are always skipped: no news about this project.
			if files := slices.DeleteFunc(slices.Clone(fact.Files), func(name string) bool { return strings.HasSuffix(name, "(skipped folder)") }); len(files) > 0 {
				parts = append(parts, "not read: "+strings.Join(files, ", "))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n- The project: " + strings.Join(parts, "; ") + "."
}
