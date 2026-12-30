package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Chats belong to the folder they were made in. /sessions lists them all: a
// chat is opened or removed, and one of another project also brought here.

// resumeMenu is that list: this project's chats, newest first, then the other
// projects. Typing searches the chats of every project.
func (m *model) resumeMenu(sessions []savedSession) {
	var items, all []menuItem
	for _, chat := range sessions {
		row := menuItem{label: chatLabel(chat), detail: chatDate(chat), group: "This project"}
		open := func(m *model) tea.Cmd {
			if m.busy || m.working {
				m.waitsForWork("sessions")
				return nil
			}
			if err := m.resume(chat.id); err != nil {
				m.addBlock("notice", "Resume", err.Error())
			}
			return tea.Batch(m.refreshLimits(), m.askToGoOn())
		}
		if row.pick = open; m.openHere(m.stateDir, chat) {
			row.detail += " · this chat"
		} else {
			row.pick = func(m *model) tea.Cmd {
				m.openMenu(row.label, []menuItem{{label: "Open", pick: open}, m.removeRow(m.stateDir, chat, (*model).sessionsAgain)})
				return nil
			}
		}
		items = append(items, row)
	}
	for _, row := range m.removeAllRow(m.stateDir, "this project", sessions, (*model).sessionsAgain) {
		row.group = "This project"
		items = append(items, row)
	}
	for _, p := range everyProject() {
		if p.box == m.stateDir {
			continue
		}
		detail := tasksWordAs(p.chats, "chat") + " · last used " + p.used.Format("2 Jan") + " · " + p.folder
		if p.gone {
			detail = tasksWordAs(p.chats, "chat") + " · its folder was moved or removed: " + p.folder
		}
		items = append(items, menuItem{label: filepath.Base(p.folder), detail: detail, group: "Other projects", pick: func(m *model) tea.Cmd {
			m.otherChatsMenu(p)
			return nil
		}})
		if chats, err := (&model{stateDir: p.box}).savedSessions(); err == nil {
			for _, chat := range chats {
				all = append(all, m.otherChat(p, chat, filepath.Base(p.folder)))
			}
		}
	}
	m.openMenu("Your chats", items).all = all
}

// sessionsAgain shows the list as it is after a removal; Esc closes it.
func (m *model) sessionsAgain() {
	m.menu = nil
	m.handleResume("sessions", []string{"/sessions"})
	if m.menu != nil {
		m.menu.back = func(m *model) {
			m.menu = nil
			m.input.Focus()
		}
	}
}

func (m *model) otherChatsMenu(p knownProject) {
	chats, err := (&model{stateDir: p.box}).savedSessions()
	if err != nil {
		m.addBlock("notice", "Resume", err.Error())
		return
	}
	if len(chats) == 0 {
		m.sessionsAgain()
		return
	}
	var items []menuItem
	for _, chat := range chats {
		items = append(items, m.otherChat(p, chat, ""))
	}
	if !m.launch && m.stateDir != "" {
		if _, _, _, open := m.openPlan(); !open {
			items = append(items, menuItem{label: "This project moved here: bring its chats and plan", detail: "a copy; what you allowed there is asked again here", pick: func(m *model) tea.Cmd { return m.bringProject(p) }})
		}
	}
	name := filepath.Base(p.folder)
	items = append(items, m.removeAllRow(p.box, name, chats, func(m *model) { m.otherChatsAgain(p) })...)
	m.openMenu(name, items)
}

func (m *model) otherChatsAgain(p knownProject) {
	m.menu = nil
	if m.otherChatsMenu(p); m.menu != nil && m.menu.back == nil {
		m.menu.back = (*model).sessionsAgain
	}
}

func (m *model) otherChat(p knownProject, chat savedSession, in string) menuItem {
	row := menuItem{label: chatLabel(chat), detail: chatDate(chat)}
	if in != "" {
		row.detail = in + " · " + row.detail
	}
	row.pick = func(m *model) tea.Cmd {
		open := menuItem{label: "Open", detail: "in its own project: " + p.folder, pick: func(m *model) tea.Cmd {
			if m.busy || m.working {
				m.waitsForWork("sessions")
				return nil
			}
			m.nextProject, m.openSession = p.folder, chat.id
			return tea.Quit
		}}
		if p.gone {
			open.detail = "its folder is gone: " + p.folder
			open.pick = func(m *model) tea.Cmd {
				m.addBlock("notice", "Resume", "The folder of this chat is gone ("+p.folder+"). Open the project it belongs to now, then /sessions brings it there.")
				return nil
			}
		}
		var items []menuItem
		if !p.gone || m.launch {
			items = append(items, open)
		}
		if !m.launch {
			items = append(items, menuItem{label: "Bring a copy here", detail: "it goes on in this project; the original stays", pick: func(m *model) tea.Cmd {
				if m.busy || m.working {
					m.waitsForWork("sessions")
					return nil
				}
				err := copyChat(p.box, m.stateDir, chat.id)
				if err == nil {
					err = m.resume(chat.id)
				}
				if err != nil {
					m.addBlock("notice", "Resume", err.Error())
				}
				return tea.Batch(m.refreshLimits(), m.askToGoOn())
			}})
		}
		m.openMenu(row.label, append(items, m.removeRow(p.box, chat, func(m *model) { m.otherChatsAgain(p) })))
		return nil
	}
	return row
}

// removeRow removes one chat, and removeAllRow every chat of a project but
// the one open here. Nothing goes before the owner's yes; again shows the
// list that is left.
func (m *model) removeRow(box string, chat savedSession, again func(m *model)) menuItem {
	return menuItem{label: "Remove", detail: "the project's files and plan stay", pick: func(m *model) tea.Cmd {
		m.confirmMenu("Remove the chat "+chatLabel(chat)+" for good? The project's files and plan stay", "Remove the chat", "Keep it", func(m *model) {
			m.removeChats(box, []savedSession{chat})
			again(m)
		})
		return nil
	}}
}

func (m *model) removeAllRow(box, project string, chats []savedSession, again func(m *model)) []menuItem {
	all := slices.DeleteFunc(slices.Clone(chats), func(chat savedSession) bool { return m.openHere(box, chat) })
	if len(all) < 2 {
		return nil
	}
	detail := "none is left, so the project leaves the list"
	if len(all) < len(chats) {
		detail = "the chat open now stays"
	}
	return []menuItem{{label: fmt.Sprintf("Remove all %d chats of %s", len(all), project), detail: detail, pick: func(m *model) tea.Cmd {
		m.confirmMenu(fmt.Sprintf("Remove %d chats of %s for good? The project's files and plan stay", len(all), project), "Remove them", "Keep them", func(m *model) {
			m.removeChats(box, all)
			again(m)
		})
		return nil
	}}}
}

func (m *model) removeChats(box string, chats []savedSession) {
	there := m
	if box != m.stateDir {
		there = &model{stateDir: box, windowLock: m.windowLock}
	}
	var kept []string
	for _, chat := range chats {
		if err := there.deleteSavedSession(chat.id); err != nil {
			kept = append(kept, chatLabel(chat)+": "+err.Error())
		}
	}
	if n := len(chats) - len(kept); n > 0 {
		m.status = "Removed " + tasksWordAs(n, "chat")
	}
	if len(kept) > 0 {
		m.addBlock("notice", "Not removed", strings.Join(kept, "\n"))
	}
}

func (m *model) openHere(box string, chat savedSession) bool {
	return m.sessionPath != "" && samePath(m.sessionPath, filepath.Join(box, chat.id+".json"))
}

func chatLabel(chat savedSession) string {
	if chat.preview != "" {
		return chat.preview
	}
	return chat.id
}

func chatDate(chat savedSession) string {
	return chat.updated.Local().Format("Jan 2, 2006 at 15:04")
}
