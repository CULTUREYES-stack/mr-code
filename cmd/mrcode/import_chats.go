package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	_ "modernc.org/sqlite"
)

// foreignChat is a conversation another coding agent kept for this folder.
type foreignChat struct {
	Agent, ID, Title, Source string
	Updated                  time.Time
}

// importedDir keeps the chats brought in from other agents: private to this
// computer, apart from Mr. Code's own chats so /sessions stays his.
func importedDir(stateDir string) string { return filepath.Join(stateDir, "imported") }

// importedFile is where one foreign chat is kept; importing it again replaces
// it, so a chat is never there twice.
func importedFile(stateDir string, c foreignChat) string {
	name := strings.ToLower(strings.ReplaceAll(c.Agent, " ", "-")) + "-" + safeName.ReplaceAllString(c.ID, "_")
	return filepath.Join(importedDir(stateDir), "session-"+name+".json")
}

var safeName = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// sameFolder reports whether a chat's folder is this project's.
func sameFolder(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	clean := func(p string) string {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return filepath.Clean(p)
	}
	a, b = clean(a), clean(b)
	if one, err := os.Stat(a); err == nil {
		if other, err := os.Stat(b); err == nil {
			return os.SameFile(one, other)
		}
	}
	return a == b || runtime.GOOS != "linux" && strings.EqualFold(a, b)
}

// findForeignChats lists the chats Claude Code, Codex and OpenCode kept for
// this folder, newest first. It reads each chat's folder field, never guesses
// from names.
func findForeignChats(root, home string) []foreignChat {
	var chats []foreignChat
	chats = append(chats, claudeChats(root, home)...)
	chats = append(chats, codexChats(root, home)...)
	chats = append(chats, openCodeChats(root, home)...)
	sort.SliceStable(chats, func(i, j int) bool { return chats[i].Updated.After(chats[j].Updated) })
	return chats
}

// eachLine calls line for every JSON line of a file until it returns false.
func eachLine(path string, line func(map[string]any) bool) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		if !line(record) {
			break
		}
	}
	return scanner.Err()
}

func text(v any) string { s, _ := v.(string); return s }

func field(v any, path ...string) any {
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}

func claudeChats(root, home string) []foreignChat {
	var chats []foreignChat
	dirs, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*"))
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		for _, path := range files {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			chat := foreignChat{Agent: "Claude Code", ID: strings.TrimSuffix(filepath.Base(path), ".jsonl"), Source: path, Updated: info.ModTime()}
			here, first := false, ""
			_ = eachLine(path, func(r map[string]any) bool {
				if cwd := text(r["cwd"]); cwd != "" && !here {
					if here = sameFolder(cwd, root); !here {
						return false
					}
				}
				if title := text(r["aiTitle"]); title != "" {
					chat.Title = title
				}
				if first == "" && text(r["type"]) == "user" && r["isMeta"] != true {
					first = text(field(r, "message", "content"))
				}
				return true
			})
			if here {
				chat.Title = cmpTitle(chat.Title, first)
				chats = append(chats, chat)
			}
		}
	}
	return chats
}

func codexChats(root, home string) []foreignChat {
	var chats []foreignChat
	for _, place := range []string{"sessions", "archived_sessions"} {
		_ = filepath.WalkDir(filepath.Join(home, ".codex", place), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || filepath.Ext(path) != ".jsonl" {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			chat := foreignChat{Agent: "Codex", ID: strings.TrimSuffix(d.Name(), ".jsonl"), Source: path, Updated: info.ModTime()}
			here, seen := false, 0
			_ = eachLine(path, func(r map[string]any) bool {
				seen++
				if text(r["type"]) == "session_meta" {
					here = sameFolder(text(field(r, "payload", "cwd")), root)
					if id := text(field(r, "payload", "id")); id != "" {
						chat.ID = id
					}
					if !here {
						return false
					}
				}
				if here && chat.Title == "" {
					if role, said := codexSaid(r); role == "user" {
						chat.Title = said
					}
				}
				return chat.Title == "" && seen < 400
			})
			if here {
				chat.Title = cmpTitle(chat.Title, "")
				chats = append(chats, chat)
			}
			return nil
		})
	}
	return chats
}

// openCodeDB is OpenCode's own store of chats.
func openCodeDB(home string) string {
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

// openReadOnly opens a SQLite store for reading only, while its own program
// may still be writing it.
func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(3000)")
}

func openCodeChats(root, home string) []foreignChat {
	db, err := openReadOnly(openCodeDB(home))
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, title, directory, time_updated FROM session WHERE parent_id IS NULL")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var chats []foreignChat
	for rows.Next() {
		var id, title, dir string
		var updated int64
		if rows.Scan(&id, &title, &dir, &updated) != nil || !sameFolder(dir, root) {
			continue
		}
		chats = append(chats, foreignChat{Agent: "OpenCode", ID: id, Title: cmpTitle(title, ""), Source: id, Updated: time.UnixMilli(updated)})
	}
	return chats
}

func cmpTitle(title, first string) string {
	title = strings.Join(strings.Fields(maskSecrets(cmpOr(title, first))), " ")
	if title == "" {
		return "(no title)"
	}
	if r := []rune(title); len(r) > 80 {
		title = string(r[:79]) + "…"
	}
	return title
}

func cmpOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// injected is a block an agent adds to a person's turn on its own (its
// instructions, the environment), not what the person said.
var injected = regexp.MustCompile(`(?s)^\s*<([a-z][a-z_ -]*)>.*</([a-z][a-z_ -]*)>\s*$`)

// codexSaid is what a Codex record says, and who said it.
func codexSaid(r map[string]any) (role, said string) {
	if text(r["type"]) != "response_item" {
		return "", ""
	}
	payload, _ := r["payload"].(map[string]any)
	switch text(payload["type"]) {
	case "message":
		role = text(payload["role"])
		if role != "user" && role != "assistant" {
			return "", ""
		}
		parts, _ := payload["content"].([]any)
		var b []string
		for _, part := range parts {
			if t := text(field(part, "text")); t != "" && !(role == "user" && injected.MatchString(t)) {
				b = append(b, t)
			}
		}
		return role, strings.Join(b, "\n\n")
	case "function_call", "custom_tool_call":
		return "assistant", "→ " + text(payload["name"])
	}
	return "", ""
}

// readForeignChat turns a foreign chat into the spoken turns: what the person
// said and what the agent answered, with each tool it used named on its own
// line. Thinking, tool outputs and the agent's own records stay out.
func readForeignChat(c foreignChat, home string) ([]provider.Message, error) {
	var out []provider.Message
	add := func(role, said string) {
		said = strings.TrimSpace(maskSecrets(said))
		if said == "" || role != "user" && role != "assistant" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content += "\n\n" + said
			return
		}
		out = append(out, provider.Message{Role: role, Content: said})
	}
	switch c.Agent {
	case "Claude Code":
		err := eachLine(c.Source, func(r map[string]any) bool {
			kind := text(r["type"])
			if (kind != "user" && kind != "assistant") || r["isSidechain"] == true || r["isMeta"] == true {
				return true
			}
			switch content := field(r, "message", "content").(type) {
			case string:
				if kind == "assistant" || !injected.MatchString(content) {
					add(kind, content)
				}
			case []any:
				for _, block := range content {
					switch text(field(block, "type")) {
					case "text":
						add(kind, text(field(block, "text")))
					case "tool_use":
						add("assistant", "→ "+text(field(block, "name")))
					}
				}
			}
			return true
		})
		if err != nil {
			return nil, err
		}
	case "Codex":
		if err := eachLine(c.Source, func(r map[string]any) bool { add(codexSaid(r)); return true }); err != nil {
			return nil, err
		}
	case "OpenCode":
		db, err := openReadOnly(openCodeDB(home))
		if err != nil {
			return nil, err
		}
		defer db.Close()
		rows, err := db.Query(`SELECT m.data, p.data FROM message m JOIN part p ON p.message_id = m.id WHERE m.session_id = ? ORDER BY m.time_created, m.id, p.id`, c.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var message, part string
			if rows.Scan(&message, &part) != nil {
				continue
			}
			var m, p map[string]any
			if json.Unmarshal([]byte(message), &m) != nil || json.Unmarshal([]byte(part), &p) != nil {
				continue
			}
			switch text(p["type"]) {
			case "text":
				add(text(m["role"]), text(p["text"]))
			case "tool":
				add("assistant", "→ "+text(p["tool"]))
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("Mr. Code does not read " + c.Agent + "'s chats")
	}
	if len(out) == 0 {
		return nil, errors.New("nothing was said in it")
	}
	return out, nil
}

// secretLike are keys and tokens people paste into chats. They are hidden
// before an imported chat is kept, so no key travels to a model from there.
var secretLike = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|sk_(?:live|test)_[A-Za-z0-9]{16,}|nvapi-[A-Za-z0-9_-]{16,}|hf_[A-Za-z0-9]{20,}|AIza[A-Za-z0-9_-]{30,}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|xox[abposr]-[A-Za-z0-9-]{10,}|AKIA[A-Z0-9]{16}|whsec_[A-Za-z0-9]{16,}|opsk_[A-Za-z0-9_-]{16,}|org_[A-Za-z0-9]{20,})|(?i:bearer\s+)[A-Za-z0-9._~+/=-]{20,}`)

func maskSecrets(s string) string {
	return tools.MaskKeys(secretLike.ReplaceAllStringFunc(s, func(found string) string {
		if strings.HasPrefix(strings.ToLower(found), "bearer") {
			return "Bearer [hidden]"
		}
		return found[:min(4, len(found))] + "…[hidden]"
	}))
}

// importChat keeps a foreign chat in Mr. Code's store, whole, after a line
// saying where it came from.
func (m *model) importChat(c foreignChat, home string) (int, error) {
	said, err := readForeignChat(c, home)
	if err != nil {
		return 0, err
	}
	head := provider.Message{Role: "user", Note: true, Content: fmt.Sprintf("Imported from %s · %s · last used %s · %d turns. What the person said and what the agent answered, kept whole; each tool it used is named on a line of its own, its output left out; keys are hidden.", c.Agent, c.Title, c.Updated.Format("Jan 2, 2006"), len(said))}
	data, err := json.Marshal(append([]provider.Message{head}, said...))
	if err != nil {
		return 0, err
	}
	return len(said), writeState(importedFile(m.stateDir, c), data, false)
}

// importedChats are the chats kept from other agents, newest first.
func importedChats(stateDir string) []os.FileInfo {
	if stateDir == "" {
		return nil
	}
	files, _ := os.ReadDir(importedDir(stateDir))
	var out []os.FileInfo
	for _, f := range files {
		if info, err := f.Info(); err == nil && f.Type().IsRegular() && strings.HasPrefix(f.Name(), "session-") && filepath.Ext(f.Name()) == ".json" {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime().After(out[j].ModTime()) })
	return out
}

// importedChatTool lets the model read the chats imported from other agents
// in full, page by page, the way it reads a file.
func importedChatTool(stateDir string) agent.Tool {
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_imported_chat", Description: "Read the chats from other agents the owner brought in.\n- Without id: list them. With id: its turns, starting at from.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]string{"type": "string", "description": "The chat's id from the list"}, "from": map[string]string{"type": "integer", "description": "The first turn to read, counted from 0"}}}}, Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct {
			ID   string `json:"id"`
			From int    `json:"from"`
		}
		_ = json.Unmarshal(raw, &args)
		chats := importedChats(stateDir)
		if args.ID == "" {
			if len(chats) == 0 {
				return agent.ToolResult{Content: "No chat from another agent is imported for this project. The owner imports them with /import chats."}, nil
			}
			var b strings.Builder
			for _, info := range chats {
				id := strings.TrimSuffix(strings.TrimPrefix(info.Name(), "session-"), ".json")
				head := ""
				if data, err := os.ReadFile(filepath.Join(importedDir(stateDir), info.Name())); err == nil {
					if said, err := readSession(data); err == nil && len(said) > 0 {
						head = strings.TrimPrefix(said[0].Content, "Imported from ")
						head, _, _ = strings.Cut(head, ". What the person")
					}
				}
				fmt.Fprintf(&b, "- %s · %s\n", id, head)
			}
			return agent.ToolResult{Content: b.String()}, nil
		}
		data, err := os.ReadFile(filepath.Join(importedDir(stateDir), "session-"+safeName.ReplaceAllString(args.ID, "_")+".json"))
		if err != nil {
			return agent.ToolResult{Content: "No imported chat has that id; call read_imported_chat without an id for the list.", IsError: true}, nil
		}
		said, err := readSession(data)
		if err != nil {
			return agent.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		const page = 48 << 10
		var b strings.Builder
		at := max(0, args.From)
		for ; at < len(said) && b.Len() < page; at++ {
			who := "Person"
			if said[at].Role == "assistant" {
				who = "Agent"
			} else if said[at].Note && at == 0 {
				who = "Mr. Code"
			} else if said[at].Note {
				who = "Exported file"
			}
			fmt.Fprintf(&b, "[%d] %s:\n%s\n\n", at, who, said[at].Content)
		}
		if at < len(said) {
			fmt.Fprintf(&b, "(%d of %d turns read; go on with from=%d)", at, len(said), at)
		} else {
			fmt.Fprintf(&b, "(end of the chat, %d turns)", len(said))
		}
		return agent.ToolResult{Content: b.String()}, nil
	}}
}

// recapAsk is the owner's message that asks for the one recap of every
// imported chat.
const recapAsk = "Read every chat I imported from other agents, in full, with read_imported_chat. Then write one recap of them all for this project: what was decided, what was built, what is still open, and the small details that are easy to forget, each with the chat it came from."

// importChatsMenu lists the chats other agents kept for this folder.
func (m *model) importChatsMenu() {
	if m.launch || m.stateDir == "" {
		m.addBlock("notice", "Import chats", "Open a project first: chats are imported for the folder they were held in.")
		return
	}
	home, _ := os.UserHomeDir()
	found := findForeignChats(m.root, home)
	kept := map[string]bool{}
	for _, info := range importedChats(m.stateDir) {
		kept[info.Name()] = true
	}
	var items []menuItem
	if len(found) > 0 {
		items = append(items, menuItem{label: "Import all " + tasksWordAs(len(found), "chat"), detail: "kept whole in Mr. Code's store on this computer; the model reads them when the work needs them", pick: func(m *model) tea.Cmd {
			m.importChatsNow(found, home)
			return nil
		}})
	}
	if n := len(kept); n > 0 {
		var size int64
		for _, info := range importedChats(m.stateDir) {
			size += info.Size()
		}
		items = append(items, menuItem{label: "Recap the imported chats", detail: fmt.Sprintf("%s, about %d KB for the model to read, so it costs a model reply; the recap stays in this chat", tasksWordAs(n, "chat"), size>>10), pick: func(m *model) tea.Cmd {
			if m.noModel() {
				_, cmd := m.submitLine(recapAsk)
				return cmd
			}
			return m.sendMessage(recapAsk)
		}})
	}
	for _, c := range found {
		chat := c
		state := "available"
		if kept[filepath.Base(importedFile(m.stateDir, chat))] {
			state = "imported"
		}
		items = append(items, menuItem{label: chat.Title, detail: chat.Updated.Format("Jan 2, 2006"), group: chat.Agent, state: state, pick: func(m *model) tea.Cmd {
			m.importChatsNow([]foreignChat{chat}, home)
			return nil
		}})
	}
	items = append(items, menuItem{label: "From Hermes, another agent or a file…", detail: "export the chat there, then give Mr. Code the file or its folder", pick: func(m *model) tea.Cmd {
		m.addBlock("notice", "Import an exported chat", exportGuide(m.root))
		return typeCommand("/import chats ")(m)
	}})
	if len(found) == 0 && len(kept) == 0 {
		m.addBlock("notice", "Import chats", "No chat from Claude Code, Codex or OpenCode was held in this folder.\n\n"+exportGuide(m.root))
		return
	}
	m.openMenu("Chats from other agents in this folder", items)
}

func (m *model) importChatsNow(chats []foreignChat, home string) {
	var done, failed []string
	turns := 0
	for _, c := range chats {
		n, err := m.importChat(c, home)
		if err != nil {
			failed = append(failed, c.Agent+" · "+c.Title+": "+err.Error())
			continue
		}
		turns += n
		done = append(done, c.Agent+" · "+c.Title)
	}
	body := ""
	if len(done) > 0 {
		body = fmt.Sprintf("Imported %s (%d turns), kept whole in Mr. Code's store on this computer, apart from your own chats. The model reads them when the work needs them; keys in them are hidden.\n- %s", tasksWordAs(len(done), "chat"), turns, strings.Join(done, "\n- "))
		if len(failed) == 0 {
			body += "\n/import chats again to recap them all at once."
		}
	}
	if len(failed) > 0 {
		body = strings.TrimSpace(body + "\nNot imported:\n- " + strings.Join(failed, "\n- "))
	}
	m.addBlock("notice", "Import chats", body)
}

// exportGuide tells the owner how to bring a chat that Mr. Code cannot read
// where it is: export it from its agent, then hand him the file.
func exportGuide(root string) string {
	return "From Hermes: hermes sessions export --format md --cwd " + quoteArg(root) + " ./hermes-chats, then /import chats ./hermes-chats\n" +
		"From Claude Code, one chat: /export in that chat saves it to a file, then /import chats <that file>\n" +
		"From any other agent: export the chat as text, Markdown or JSON, then /import chats <the file or its folder>"
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " '\"\\$`") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// importedFileLimit is the largest exported chat file brought in.
const importedFileLimit = 64 << 20

// importExported brings in chats exported to files: one file, or every text,
// Markdown or JSON file in a folder, each kept whole as a chat of its own.
func (m *model) importExported(path string) string {
	if m.launch || m.stateDir == "" {
		return "Open a project first: chats are imported for the folder they belong to."
	}
	path = m.typedPath(path)
	info, err := os.Stat(path)
	if err != nil {
		return "Nothing found at " + path + ".\n\n" + exportGuide(m.root)
	}
	files := []string{path}
	if info.IsDir() {
		files = nil
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".md", ".txt", ".json", ".jsonl", ".qmd":
				if e.Type().IsRegular() {
					files = append(files, filepath.Join(path, e.Name()))
				}
			}
		}
	}
	var done, failed []string
	for _, file := range files {
		if err := m.keepExported(file); err != nil {
			failed = append(failed, filepath.Base(file)+": "+err.Error())
			continue
		}
		done = append(done, filepath.Base(file))
	}
	body := ""
	if len(done) > 0 {
		body = fmt.Sprintf("Imported %s, kept whole in Mr. Code's store on this computer, apart from your own chats; keys in them are hidden.\n- %s", tasksWordAs(len(done), "exported chat"), strings.Join(done, "\n- "))
	}
	if len(failed) > 0 {
		body = strings.TrimSpace(body + "\nNot imported:\n- " + strings.Join(failed, "\n- "))
	}
	if body == "" {
		body = "No text, Markdown or JSON file in " + path + "."
	}
	return body
}

// typedPath is a path as the owner typed it: in quotes or not, from ~, or
// from the project.
func (m *model) typedPath(path string) string {
	path = strings.TrimSpace(path)
	if n := len(path); n > 1 && (path[0] == '"' || path[0] == '\'') && path[n-1] == path[0] {
		path = path[1 : n-1]
	}
	home, _ := os.UserHomeDir()
	switch {
	case strings.HasPrefix(path, "~"):
		return folderPath(home, path)
	case !filepath.IsAbs(path):
		return filepath.Join(m.root, path)
	}
	return path
}

func (m *model) keepExported(file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if info.Size() > importedFileLimit {
		return fmt.Errorf("larger than %d MB", importedFileLimit>>20)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	whole := strings.TrimSpace(maskSecrets(string(data)))
	if whole == "" {
		return errors.New("it is empty")
	}
	said := []provider.Message{{Role: "user", Note: true, Content: fmt.Sprintf("Imported from the exported file %s · %s. Kept whole as it was written, in parts; keys are hidden.", filepath.Base(file), info.ModTime().Format("Jan 2, 2006"))}}
	// Kept in parts at line ends, so each page the model reads stays whole.
	for whole != "" {
		cut := len(whole)
		if cut > 32<<10 {
			cut = 32 << 10
			if nl := strings.LastIndex(whole[:cut], "\n"); nl > 0 {
				cut = nl + 1
			}
		}
		said = append(said, provider.Message{Role: "user", Note: true, Content: whole[:cut]})
		whole = whole[cut:]
	}
	data, err = json.Marshal(said)
	if err != nil {
		return err
	}
	id := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	if ext := filepath.Ext(file); !strings.EqualFold(ext, ".md") {
		id += ext // chat.md and chat.json are two chats
	}
	if safeName.MatchString(id) {
		// The kept name has only plain letters: this tells two such files apart.
		sum := sha256.Sum256([]byte(filepath.Base(file)))
		id += "-" + hex.EncodeToString(sum[:4])
	}
	c := foreignChat{Agent: "File", ID: id}
	return writeState(importedFile(m.stateDir, c), data, false)
}
