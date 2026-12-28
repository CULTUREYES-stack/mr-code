package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The home folder is where Mr. Code is started, never a project. Started
// there, Mr. Code holds a conversation only: no plan, job, proof or saved
// output. The model finds the project the owner means and opens it, and the
// conversation moves into that project's own storage and carries on there, the
// way each project keeps its own sessions in every agent the owner knows.

// homeRoot reports whether root is only a launch place: the owner's home
// folder, a folder that holds it, or the top of the disk.
func homeRoot(root string) bool { return tools.LaunchFolder(root) }

// noFolderYet refuses what belongs to a project while none is open.
const noFolderYet = "no project is open. Open the folder the work will be made in with open_project first"

const launchNote = "No project is open yet. This is the owner's home folder, only a launch place: nothing is planned, changed or proven here." +
	"\n- Find the folder the owner means. list_files lists one level and marks projects; search_files needs a folder in path here." +
	"\n- A folder to read or learn from is read from here, by its path." +
	"\n- Work: open_project with the folder it is made in; continue goes on with the latest talk there; create makes a new one, once you know its name." +
	"\n- Two folders could be meant: ask which one."

// openProjectTool opens the project folder and hands the conversation to it.
// It ends the turn: the next step runs inside the project. opened receives the
// folder; approve asks the owner before a new folder is made, and before a
// conversation leaves the project it is in. from is the folder open now.
func openProjectTool(home, from string, approve func(context.Context, string, string) (bool, error), opened func(string, bool)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "open_project",
			Description: "Open the folder the work is made in. This conversation moves there, with a plan that waits.\n- A folder only to read: read it by its full path, from here.\n- continue true: its latest talk goes on. create true: the owner asked for a new project.\n- Two folders could be meant: ask which.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":     map[string]any{"type": "string", "description": "The project folder, absolute or relative to the home folder"},
					"create":   map[string]any{"type": "boolean", "description": "Create the folder for a new project"},
					"continue": map[string]any{"type": "boolean", "description": "Continue the project's latest conversation"},
				},
				"required":             []string{"path"},
				"additionalProperties": false,
			},
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var input struct {
				Path     string `json:"path"`
				Create   bool   `json:"create"`
				Continue bool   `json:"continue"`
			}
			if err := json.Unmarshal(raw, &input); err != nil || strings.TrimSpace(input.Path) == "" {
				return agent.ToolResult{}, errors.New("path is required")
			}
			path, err := projectFolder(home, home, input.Path)
			created := false
			if errors.Is(err, errNoFolder) && input.Create {
				path, err = createProjectFolder(ctx, home, input.Path, approve)
				created = err == nil
			}
			if err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			if path == from {
				return agent.ToolResult{Content: path + " is the project already open."}, nil
			}
			if !homeRoot(from) && !created && approve != nil {
				ok, err := approve(ctx, "Open project", "Folder: "+path+"\nThis conversation, and a plan still waiting, move there from "+from+".")
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: "The owner keeps working in " + from + ". Go on with their request from here; read " + path + " by its full path.", IsError: true}, nil
				}
			}
			if opened != nil {
				opened(path, input.Continue)
			}
			return agent.ToolResult{Content: "Opening " + path + ". The conversation continues inside that project.", EndTurn: true}, nil
		},
	}
}

var errNoFolder = errors.New("folder not found")

// createProjectFolder makes a new project folder inside the home folder, once
// the owner says yes.
func createProjectFolder(ctx context.Context, home, path string, approve func(context.Context, string, string) (bool, error)) (string, error) {
	path = folderPath(home, path)
	rel, err := filepath.Rel(home, path)
	if err != nil || !filepath.IsLocal(rel) || strings.ContainsAny(filepath.ToSlash(path), "\"\\\n\r") {
		return "", fmt.Errorf("a new project folder is made inside the home folder, with a plain name; %s is not", path)
	}
	// A link inside the home folder may lead out of it.
	above := filepath.Dir(path)
	for above != filepath.Dir(above) {
		if _, err := os.Lstat(above); err == nil {
			break
		}
		above = filepath.Dir(above)
	}
	real, err := filepath.EvalSymlinks(above)
	if err != nil {
		return "", err
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(realHome, real); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s leads out of the home folder, to %s", path, real)
	}
	if approve == nil {
		return "", errors.New("creating a folder needs the owner's approval")
	}
	ok, err := approve(ctx, "Create folder", "Folder: "+path+"\nThis conversation, and a plan still waiting, move there.")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("the owner did not approve creating " + path)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", fmt.Errorf("could not create %s: %w", path, err)
	}
	return projectFolder(home, home, path)
}

func folderPath(home, path string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		path = home
	} else if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rest)
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(home, path)
	}
	return filepath.Clean(path)
}

// projectFolder resolves a project folder named relative to base. It must be a
// real folder that is not a launch folder (the home folder, a folder holding
// it, the top of the disk).
func projectFolder(home, base, path string) (string, error) {
	if path = strings.TrimSpace(path); path == "~" || strings.HasPrefix(path, "~/") {
		path = folderPath(home, path)
	} else {
		path = folderPath(base, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s; list its parent folder to find the right name", errNoFolder, path)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", resolved)
	}
	if homeRoot(resolved) {
		return "", errors.New("that is the home folder, a folder above it, or the top of the disk, not a project; choose the project's own folder")
	}
	return resolved, nil
}

// hasOwnerWords reports whether the conversation holds anything the owner said.
func hasOwnerWords(messages []provider.Message) bool {
	for _, message := range messages {
		if message.Role == "user" && !message.Note && strings.TrimSpace(message.Content) != "" {
			return true
		}
	}
	return false
}

var savedOutput = regexp.MustCompile(`output-[0-9a-f]{64}\.txt`)

// carryToProject moves the conversation into the project's own storage. The
// folder it came from keeps no copy. With continueLast, the project's latest
// conversation goes on with this one added after it. It returns the session
// name to open there.
func (m *model) carryToProject(project string, continueLast bool) (string, error) {
	dir, err := sessionDir(project)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("session-%s-%d", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
	messages := m.messages
	fresh := true
	draft, draftErr := os.ReadFile(m.sessionPath + ".draft.md")
	waiting := draftErr == nil && m.sessionPath != ""
	if continueLast {
		there := &model{root: project, stateDir: dir, windowLock: m.windowLock}
		if sessions, err := there.savedSessions(); err == nil && len(sessions) > 0 {
			last := filepath.Join(dir, sessions[0].id+".json")
			data, err := os.ReadFile(last)
			var earlier []provider.Message
			if err == nil {
				earlier, err = readSession(data)
			}
			_, theirs := os.Stat(last + ".draft.md")
			why := ""
			switch {
			case err != nil:
				why = "could not be read"
			case there.openElsewhere(last):
				why = "is open in another window"
			case waiting && theirs == nil:
				why = "has a plan of its own waiting, as this one does"
			}
			if why != "" {
				messages = append(slices.Clip(messages), provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "The project's latest conversation " + why + ", so this one goes on beside it. /sessions opens that one."})
			} else {
				name, messages, fresh = sessions[0].id, append(earlier, m.messages...), false
			}
		}
	}
	data, err := json.Marshal(messages)
	if err != nil {
		return "", err
	}
	data = picturesHere(data, m.stateDir, dir)
	data, err = bringAlong(data, m.stateDir, dir)
	if err != nil {
		return "", err
	}
	if err := writeState(filepath.Join(dir, name+".json"), data, fresh); err != nil {
		return "", err
	}
	// A plan drafted before the project was open moves with the conversation.
	if waiting {
		if err := writeState(filepath.Join(dir, name+".json.draft.md"), draft, true); err != nil {
			return "", err
		}
	}
	// A chat that goes on keeps its own team and name; what both cost adds up.
	pieces := []string{".json.team", ".name", ".spend", ".costs"}
	if !fresh {
		pieces = nil
		if m.sessionPath != "" {
			target := filepath.Join(dir, name+".json")
			meter := &spendMeter{chat: target, chatSpent: readSpend(chatSpendPath(target)) + readSpend(chatSpendPath(m.sessionPath)), models: readModelSpend(target)}
			for model, spent := range readModelSpend(m.sessionPath) {
				meter.charged(model, spent)
			}
			meter.keep()
		}
	}
	for _, suffix := range pieces {
		if data, err := os.ReadFile(strings.TrimSuffix(m.sessionPath, ".json") + suffix); err == nil && m.sessionPath != "" {
			_ = writeState(filepath.Join(dir, name+suffix), data, false)
		}
	}
	if m.sessionPath != "" && filepath.Dir(m.sessionPath) == m.stateDir {
		for _, suffix := range append([]string{".json", ".json.lock"}, chatPieces...) {
			_ = os.Remove(strings.TrimSuffix(m.sessionPath, ".json") + suffix)
		}
	}
	return name, nil
}

// knownProject is a project folder the owner has worked on with Mr. Code.
type knownProject struct {
	folder, chat string
	used         time.Time
	// box is where its chats are kept; gone means the folder was moved or
	// removed, and only Mr. Code's records are left.
	box   string
	chats int
	gone  bool
}

// knownProjectList reads every project box that still has its folder and at
// least one conversation, newest first.
func knownProjectList(limit int) []knownProject {
	found := slices.DeleteFunc(everyProject(), func(p knownProject) bool { return p.gone })
	return found[:min(len(found), limit)]
}

// everyProject is that list with the ones whose folder is gone.
func everyProject() []knownProject {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	boxes, _ := filepath.Glob(filepath.Join(config, "mrcode", "projects", "*", "folder"))
	var found []knownProject
	for _, mark := range boxes {
		data, err := os.ReadFile(mark)
		folder := strings.TrimSpace(string(data))
		if err != nil || folder == "" {
			continue
		}
		if _, _, copy := copyParent(folder); copy {
			// A separate copy is opened from its project, with /worktree.
			continue
		}
		info, err := os.Stat(folder)
		p := knownProject{folder: folder, box: filepath.Dir(mark), gone: err != nil || !info.IsDir()}
		sessions, _ := filepath.Glob(filepath.Join(filepath.Dir(mark), "session-*.json"))
		p.chats = len(sessions)
		for _, s := range sessions {
			if info, err := os.Stat(s); err == nil && info.ModTime().After(p.used) {
				p.used = info.ModTime()
				p.chat, _ = readName(strings.TrimSuffix(s, ".json") + ".name")
			}
		}
		if p.used.IsZero() {
			continue
		}
		found = append(found, p)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].used.After(found[j].used) })
	return found
}

// knownProjects is the same list as lines for the model to read.
func knownProjects(limit int) []string {
	var out []string
	for _, p := range knownProjectList(limit) {
		line := p.folder + " · last used " + p.used.Format("2006-01-02")
		if p.chat != "" {
			line += " · latest chat: " + p.chat
		}
		out = append(out, line)
	}
	return out
}
