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

const launchNote = "No project is open yet. Mr. Code was started in the owner's home folder, which is only a launch place: nothing is planned, changed or proven here." +
	"\n- Find the folder the owner means from the conversation. list_files lists one level at a time and marks folders that are projects; search_files needs a folder in path here." +
	"\n- A folder the owner only wants you to read, look at or learn from is read from here, by its path; it is not opened. Open the one folder where the work itself will be made." +
	"\n- When the project is clear, call open_project with its folder. The conversation then continues inside that project, with its own plan and tools; when the owner means to pick up earlier work there, set continue to true and the project's latest conversation goes on." +
	"\n- If two folders could be meant, ask the owner which one. If the owner wants a new project, ask for its name, then call open_project with create set to true."

// openProjectTool opens the project folder and hands the conversation to it.
// It ends the turn: the next step runs inside the project. opened receives the
// folder; approve asks the owner before a new folder is made, and before a
// conversation leaves the project it is in. from is the folder open now.
func openProjectTool(home, from string, approve func(context.Context, string, string) (bool, error), opened func(string, bool)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "open_project",
			Description: "Make a folder the open project and move this whole conversation, with a plan still waiting, into it.\n- Use it when the work will be made in that folder, or when the owner asks to open, switch to or create a project.\n- Never use it for a folder the owner only wants you to read or look at: read that by its full path, without opening it.\n- Ask the owner if two folders could be meant.\n- Set continue to true when the owner means to pick up earlier work in that project: its latest conversation goes on, with this one added.\n- Set create to true only when the owner asked for a new project folder.",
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
	if approve == nil {
		return "", errors.New("creating a folder needs the owner's approval")
	}
	ok, err := approve(ctx, "Create folder", "Folder: "+path)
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
	if continueLast {
		there := &model{stateDir: dir}
		if sessions, err := there.savedSessions(); err == nil && len(sessions) > 0 {
			data, err := os.ReadFile(filepath.Join(dir, sessions[0].id+".json"))
			var earlier []provider.Message
			if err == nil {
				earlier, err = readSession(data)
			}
			if err == nil {
				name, messages, fresh = sessions[0].id, append(earlier, m.messages...), false
			}
		}
	}
	data, err := json.Marshal(messages)
	if err != nil {
		return "", err
	}
	if err := writeState(filepath.Join(dir, name+".json"), data, fresh); err != nil {
		return "", err
	}
	// A plan drafted before the project was open moves with the conversation.
	if draft, err := os.ReadFile(m.sessionPath + ".draft.md"); err == nil && m.sessionPath != "" {
		if err := writeState(filepath.Join(dir, name+".json.draft.md"), draft, true); err != nil {
			return "", err
		}
	}
	for _, suffix := range []string{".json.team", ".name", ".spend", ".costs"} {
		if data, err := os.ReadFile(strings.TrimSuffix(m.sessionPath, ".json") + suffix); err == nil && m.sessionPath != "" {
			_ = writeState(filepath.Join(dir, name+suffix), data, false)
		}
	}
	// Saved outputs the conversation points at go with it.
	for _, saved := range savedOutput.FindAllString(string(data), -1) {
		if output, err := os.ReadFile(filepath.Join(m.stateDir, "artifacts", saved)); err == nil {
			_ = writeState(filepath.Join(dir, "artifacts", saved), output, false)
		}
	}
	if m.sessionPath != "" && filepath.Dir(m.sessionPath) == m.stateDir {
		for _, suffix := range append([]string{".json", ".json.lock"}, chatPieces...) {
			_ = os.Remove(strings.TrimSuffix(m.sessionPath, ".json") + suffix)
		}
	}
	return name, nil
}

// knownProjects lists the projects the owner has worked in, newest first, from
// Mr. Code's own records: each project's box holds its folder. A folder that
// is gone is left out.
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
