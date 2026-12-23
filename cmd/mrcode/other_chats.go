package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Chats belong to the folder they were made in. From any other folder they
// are listed, opened where they are, or brought here.

func (m *model) otherChatsMenu(p knownProject) {
	there := &model{stateDir: p.box}
	chats, err := there.savedSessions()
	if err != nil {
		m.addBlock("notice", "Resume", err.Error())
		return
	}
	var items []menuItem
	if !m.launch && m.stateDir != "" {
		if _, _, _, open := m.openPlan(); !open {
			items = append(items, menuItem{label: "This project moved here: bring its chats and plan", detail: "a copy; what you allowed there is asked again here", pick: func(m *model) tea.Cmd { return m.bringProject(p) }})
		}
	}
	for _, chat := range chats {
		items = append(items, m.otherChat(p, chat, ""))
	}
	m.openMenu(filepath.Base(p.folder), items)
}

func (m *model) otherChat(p knownProject, chat savedSession, in string) menuItem {
	label := chat.preview
	if label == "" {
		label = chat.id
	}
	detail := chat.updated.Local().Format("Jan 2, 2006 at 15:04")
	if in != "" {
		detail = in + " · " + detail
	}
	open := func(m *model) tea.Cmd {
		if m.busy || m.working {
			m.waitsForWork("resume")
			return nil
		}
		m.nextProject, m.openSession = p.folder, chat.id
		return tea.Quit
	}
	return menuItem{label: label, detail: detail, pick: func(m *model) tea.Cmd {
		if m.launch && !p.gone {
			return open(m)
		}
		var items []menuItem
		if !p.gone {
			items = append(items, menuItem{label: "Open it in its own project", detail: p.folder, pick: open})
		}
		if !m.launch {
			items = append(items, menuItem{label: "Bring a copy here", detail: "it goes on in this project; the original stays", pick: func(m *model) tea.Cmd {
				if m.busy || m.working {
					m.waitsForWork("resume")
					return nil
				}
				err := copyChat(p.box, m.stateDir, chat.id)
				if err == nil {
					err = m.resume(chat.id)
				}
				if err != nil {
					m.addBlock("notice", "Resume", err.Error())
				}
				return m.refreshLimits()
			}})
		}
		if len(items) == 0 {
			m.addBlock("notice", "Resume", "The folder of this chat is gone ("+p.folder+"). Open the project it belongs to now, then /resume brings it there.")
			return nil
		}
		m.openMenu(label, items)
		return nil
	}}
}

// copyChat copies one conversation with its draft plan, name, cost and the
// saved outputs it points at. Nothing that exists is replaced.
func copyChat(from, to, id string) error {
	data, err := os.ReadFile(filepath.Join(from, id+".json"))
	if err != nil {
		return err
	}
	data = picturesHere(data, from, to)
	if err := writeState(filepath.Join(to, id+".json"), data, true); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errors.New("this chat is already in this project; pick it from This project")
		}
		return err
	}
	for _, name := range []string{id + ".json.draft.md", id + ".json.team", id + ".name", id + ".spend", id + ".costs"} {
		if extra, err := os.ReadFile(filepath.Join(from, name)); err == nil {
			_ = writeState(filepath.Join(to, name), extra, true)
		}
	}
	var messages []provider.Message
	if json.Unmarshal(data, &messages) == nil {
		for _, message := range messages {
			for _, picture := range message.Images {
				name := filepath.Base(picture)
				if content, err := os.ReadFile(filepath.Join(from, "images", name)); err == nil {
					_ = writeState(filepath.Join(to, "images", name), content, true)
				}
			}
		}
	}
	for _, saved := range savedOutput.FindAllString(string(data), -1) {
		if output, err := os.ReadFile(filepath.Join(from, "artifacts", saved)); err == nil {
			_ = writeState(filepath.Join(to, "artifacts", saved), output, true)
		}
	}
	return nil
}

// picturesHere points a copied chat at the copies of its pictures.
func picturesHere(data []byte, from, to string) []byte {
	inJSON := func(dir string) []byte {
		text, _ := json.Marshal(filepath.Join(dir, "images") + string(filepath.Separator))
		return text[1 : len(text)-1]
	}
	return bytes.ReplaceAll(data, inJSON(from), inJSON(to))
}

// travels reports whether a record goes with a project to its new folder: the
// chats, the study, design and plan, and the owner's notes. What the owner
// allowed there (trust, permissions, connections) is asked again here.
func travels(rel string) bool {
	first, rest, nested := strings.Cut(rel, "/")
	if nested {
		return slices.Contains([]string{"start", "jobs", "closed", "artifacts", "images"}, first) && filepath.Base(rest) != "outside.json" && !strings.HasSuffix(rest, ".lock")
	}
	return strings.HasPrefix(rel, "session-") && !strings.HasSuffix(rel, ".lock") ||
		slices.Contains([]string{"blueprint.md", "plan.json", "memory.md", "todo.md", "prompts.jsonl"}, rel)
}

// bringProject copies everything Mr. Code kept for a project that now lives in
// this folder, then opens it again with its latest chat.
func (m *model) bringProject(p knownProject) tea.Cmd {
	if m.busy || m.working {
		m.waitsForWork("resume")
		return nil
	}
	err := filepath.WalkDir(p.box, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(p.box, path)
		if err != nil || !travels(filepath.ToSlash(rel)) {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(rel, "session-") && strings.HasSuffix(rel, ".json") {
			data = picturesHere(data, p.box, m.stateDir)
		}
		if err := writeState(filepath.Join(m.stateDir, rel), data, true); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil
	})
	if err != nil {
		m.addBlock("notice", "Resume", "Not everything could be brought here: "+err.Error())
		return nil
	}
	there := &model{stateDir: p.box}
	if chats, err := there.savedSessions(); err == nil && len(chats) > 0 {
		m.openSession = chats[0].id
	}
	m.nextProject = m.root
	return tea.Quit
}
