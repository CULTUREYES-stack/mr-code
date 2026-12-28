package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// copyChat copies one conversation with its draft plan, name, cost and the
// saved outputs it points at. Nothing that exists is replaced.
func copyChat(from, to, id string) error {
	data, err := os.ReadFile(filepath.Join(from, id+".json"))
	if err != nil {
		return err
	}
	data = picturesHere(data, from, to)
	data, err = bringAlong(data, from, to)
	if err != nil {
		return err
	}
	if err := writeState(filepath.Join(to, id+".json"), data, true); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errors.New("this chat is already in this project; pick it from This project")
		}
		return err
	}
	for _, suffix := range chatPieces {
		if suffix == ".json.plan" {
			continue // the plan stays with its project
		}
		name := id + suffix
		if extra, err := os.ReadFile(filepath.Join(from, name)); err == nil {
			_ = writeState(filepath.Join(to, name), extra, true)
		}
	}
	keepTime(filepath.Join(from, id+".json"), filepath.Join(to, id+".json"))
	return nil
}

// keepTime gives a copied chat the time of the original, so the list still
// says when it was last used.
func keepTime(from, to string) {
	if info, err := os.Stat(from); err == nil {
		_ = os.Chtimes(to, info.ModTime(), info.ModTime())
	}
}

// bringAlong copies the pictures and the saved outputs a chat points at. A
// picture whose name another one has there gets a name of its own, and the
// chat it returns points at that.
func bringAlong(data []byte, from, to string) ([]byte, error) {
	bring := func(folder, name string) error {
		content, err := os.ReadFile(filepath.Join(from, folder, name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(to, folder, name)
		if there, err := os.ReadFile(target); err == nil && !bytes.Equal(there, content) {
			sum := sha256.Sum256(content)
			ext := filepath.Ext(name)
			renamed := filepath.Join(to, folder, fmt.Sprintf("%s-%x%s", strings.TrimSuffix(name, ext), sum[:3], ext))
			old, _ := json.Marshal(target)
			now, _ := json.Marshal(renamed)
			data, target = bytes.ReplaceAll(data, old, now), renamed
		}
		if err := writeState(target, content, true); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil
	}
	var messages []provider.Message
	if json.Unmarshal(data, &messages) == nil {
		for _, message := range messages {
			for _, picture := range message.Images {
				if err := bring("images", filepath.Base(picture)); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, saved := range savedOutput.FindAllString(string(data), -1) {
		if err := bring("artifacts", saved); err != nil {
			return nil, err
		}
	}
	return data, nil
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
		m.waitsForWork("sessions")
		return nil
	}
	// What this project has of its own stays; the owner knows it before.
	var stays []string
	for rel, name := range map[string]string{"plan.json": "plan", "memory.md": "notes", "todo.md": "task list"} {
		_, here := os.Stat(filepath.Join(m.stateDir, rel))
		if _, there := os.Stat(filepath.Join(p.box, rel)); here == nil && there == nil {
			stays = append(stays, name)
		}
	}
	if len(stays) > 0 {
		slices.Sort(stays)
		m.openMenu("This project has its own "+strings.Join(stays, ", ")+": it stays, and the one from there is not brought", []menuItem{
			{label: "Bring the rest", pick: func(m *model) tea.Cmd { return m.bringRecords(p) }},
			{label: "Bring nothing", pick: func(*model) tea.Cmd { return nil }},
		})
		return nil
	}
	return m.bringRecords(p)
}

func (m *model) bringRecords(p knownProject) tea.Cmd {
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
		} else if err == nil {
			keepTime(path, filepath.Join(m.stateDir, rel))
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
