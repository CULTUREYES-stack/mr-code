package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// ReadChatsAction asks before another agent's private chats are read. It is
// asked below trusted, once for each agent in a session.
const ReadChatsAction = "Read another agent's chats"

// chatPlaces are where other agents keep the owner's conversations, under the
// home folder. Their settings, skills and rules files are not among them.
var chatPlaces = []struct{ agent, place string }{
	{"Claude Code", ".claude/projects"},
	{"Claude Code", ".claude/history.jsonl"},
	{"Claude Code", ".claude/file-history"},
	{"Claude Code", ".claude/paste-cache"},
	{"Codex", ".codex/sessions"},
	{"Codex", ".codex/archived_sessions"},
	{"Codex", ".codex/history.jsonl"},
	{"Gemini CLI", ".gemini/tmp"},
	{"Gemini CLI", ".gemini/history"},
	{"Qwen Code", ".qwen/tmp"},
	{"OpenCode", ".local/share/opencode"},
	{"Goose", ".local/share/goose/sessions"},
	{"Continue", ".continue/sessions"},
	{"Copilot", ".copilot/session-state"},
	{"Copilot", ".copilot/history-session-state"},
	{"Factory", ".factory/sessions"},
	{"Cursor", ".cursor/chats"},
	{"Cursor", ".cursor/projects"},
	{"Cursor", "Library/Application Support/Cursor/User/workspaceStorage"},
	{"Cursor", "Library/Application Support/Cursor/User/globalStorage"},
	{"Cursor", ".config/Cursor/User/workspaceStorage"},
	{"Cursor", ".config/Cursor/User/globalStorage"},
	{"Cursor", "AppData/Roaming/Cursor/User/workspaceStorage"},
	{"Cursor", "AppData/Roaming/Cursor/User/globalStorage"},
	{"Claude", "AppData/Roaming/Claude"},
	{"Claude", "Library/Application Support/Claude"},
	{"Claude", ".config/Claude"},
}

// ownChats names what Mr. Code kept of the owner's other projects.
const ownChats = "Mr. Code in your other projects"

// allowedChats are the agents whose chats are open in this session. The value
// says the trusted level opened them, with no card: they close with it.
var allowedChats sync.Map

// chatsOf names the agent whose chats a path belongs to, or "".
func chatsOf(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	home, path = strings.ToLower(resolvedPath(home)), strings.ToLower(path)
	for _, c := range chatPlaces {
		if within(filepath.Join(home, strings.ToLower(filepath.FromSlash(c.place))), path) {
			return c.agent
		}
	}
	return ""
}

func chatsClosed(path string) bool {
	agent := chatsOf(path)
	_, open := allowedChats.Load(agent)
	return agent != "" && !open
}

// ownChatsClosed reports a path among what Mr. Code kept of another project.
func (p *Project) ownChatsClosed(path string) bool {
	base := mrcodeState()
	if _, open := allowedChats.Load(ownChats); open || base == "" {
		return false
	}
	_, own := otherProjects(p.Root)
	inside := func(place string) bool {
		return within(strings.ToLower(resolvedPath(place)), strings.ToLower(path))
	}
	return (own == "" || !inside(own)) && (inside(filepath.Join(base, "projects")) || inside(filepath.Join(base, "launch")))
}

// closedChats are the real paths a command may not read now. A project that
// lives inside such a place keeps its own files.
func closedChats(projectRoot string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []string
	for _, c := range chatPlaces {
		path := filepath.Join(resolvedPath(home), filepath.FromSlash(c.place))
		if _, open := allowedChats.Load(c.agent); !open && (projectRoot == "" || !within(path, resolvedPath(projectRoot))) {
			out = append(out, path)
		}
	}
	return out
}

// askChats asks the owner when a tool's arguments lead into another agent's
// chats. It returns why the step does not run, or "".
func (p *Project) askChats(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Path, Command string
		Paths         []string
	}
	_ = json.Unmarshal(raw, &a)
	home, _ := os.UserHomeDir()
	trusted := p.Trusted != nil && p.Trusted()
	allowedChats.Range(func(agent, byLevel any) bool {
		if byLevel.(bool) && !trusted {
			allowedChats.Delete(agent)
		}
		return true
	})
	need := map[string]bool{}
	for _, name := range append(a.Paths, a.Path) {
		if name == "" {
			continue
		}
		path := strings.TrimSpace(name)
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			path = filepath.Join(home, rest)
		} else if !filepath.IsAbs(path) {
			path = filepath.Join(p.Root, path)
		}
		if path = realPath(filepath.Clean(path)); chatsClosed(path) && !within(chatsRoot(path), p.Root) {
			need[chatsOf(path)] = true
		}
		if p.ownChatsClosed(path) {
			need[ownChats] = true
		}
	}
	if a.Command != "" {
		named := strings.ReplaceAll(a.Command, `\ `, " ")
		if runtime.GOOS == "windows" {
			named = filepath.ToSlash(a.Command)
		}
		for _, c := range chatPlaces {
			if _, open := allowedChats.Load(c.agent); !open && strings.Contains(named, "/"+c.place) && !within(filepath.Join(home, filepath.FromSlash(c.place)), p.Root) {
				need[c.agent] = true
			}
		}
	}
	for agent := range need {
		if p.ApproveCommand == nil {
			return "Reading " + agent + "'s chats needs the owner's yes, and there is no one to ask here.", nil
		}
		ok, err := p.ApproveCommand(ctx, ReadChatsAction, "These are your private chats with "+agent+". What Mr. Code reads there goes to the model you use.")
		if err != nil {
			return "", err
		}
		if !ok {
			return "The owner keeps their " + agent + " chats private. Go on without them, or say what you need from them.", nil
		}
		allowedChats.Store(agent, trusted)
	}
	return "", nil
}

// chatsRoot is the place a chat path lies in.
func chatsRoot(path string) string {
	home, _ := os.UserHomeDir()
	for _, c := range chatPlaces {
		root := filepath.Join(resolvedPath(home), filepath.FromSlash(c.place))
		if within(strings.ToLower(root), strings.ToLower(path)) {
			return root
		}
	}
	return path
}

// withoutChats drops other agents' closed chats from a folder's files, so a
// search above them never reads one.
func (p *Project) withoutChats(files []string) []string {
	base := mrcodeState()
	hidden := base != "" && (within(p.Root, resolvedPath(base)) || within(resolvedPath(base), p.Root))
	for _, place := range closedChats(p.Root) {
		hidden = hidden || within(p.Root, place)
	}
	if !hidden {
		return files
	}
	kept := files[:0]
	for _, name := range files {
		if path := filepath.Join(p.Root, filepath.FromSlash(name)); !chatsClosed(path) && !p.ownChatsClosed(path) && !savedKeys(path) {
			kept = append(kept, name)
		}
	}
	return kept
}
