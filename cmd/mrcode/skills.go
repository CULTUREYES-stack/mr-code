package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/x/ansi"
)

type skillLocation struct {
	root         *os.Root
	path, source string
	// plugin is the plugin folder, for ${CLAUDE_PLUGIN_ROOT}.
	plugin string
	// foreign is one read where another agent keeps it.
	foreign bool
}

// findSkills lists Mr. Code's skills, by name: his own folders
// (~/.mrcode/skills, the project's .mrcode/skills), the shared .agents/skills
// that agents read in common, a root skills.md, his plugins', and last those
// other agents keep, read where they are.
// The caller closes the returned roots with done.
func (m *model) findSkills() (map[string]skillLocation, func(), error) {
	paths := make(map[string]skillLocation)
	var roots []*os.Root
	done := func() {
		for _, r := range roots {
			r.Close()
		}
	}
	type catalog struct {
		root         *os.Root
		path, source string
	}
	var catalogs, project []catalog
	if !m.launch {
		root, err := os.OpenRoot(m.root)
		if err != nil {
			return nil, done, err
		}
		roots = append(roots, root)
		if entries, err := fs.ReadDir(root.FS(), "."); err == nil {
			for _, entry := range entries {
				if entry.Type().IsRegular() && strings.EqualFold(entry.Name(), "skills.md") {
					paths["project"] = skillLocation{root: root, path: entry.Name(), source: "project"}
					break
				}
			}
		}
		project = []catalog{{root, ".mrcode/skills", "project"}, {root, ".agents/skills", "project"}, {root, "skills", "project"}}
	}
	if m.projectTrusted {
		catalogs = append(catalogs, project...)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if device, err := os.OpenRoot(home); err == nil {
			roots = append(roots, device)
			catalogs = append(catalogs, catalog{device, ".mrcode/skills", "device"}, catalog{device, ".agents/skills", "device .agents (shared by agents)"})
		}
	}
	// Installed plugins' skills, after the project's and this computer's own.
	type pluginCatalog struct {
		catalog
		dir, name string
	}
	var plugins []pluginCatalog
	for _, p := range loadPlugins(pluginConfigDir()).Installed {
		root, err := os.OpenRoot(p.Path)
		if err != nil {
			continue
		}
		roots = append(roots, root)
		for _, folder := range pluginSkillFolders(p.Path) {
			plugins = append(plugins, pluginCatalog{catalog{root, folder, "plugin " + p.Name + "@" + p.Marketplace}, p.Path, p.Name})
		}
	}
	for _, p := range plugins {
		if p.path == "" {
			if _, exists := paths[p.name]; !exists {
				paths[p.name] = skillLocation{root: p.root, path: "SKILL.md", source: p.source, plugin: p.dir}
			}
			continue
		}
		catalogs = append(catalogs, p.catalog)
	}
	if !m.projectTrusted {
		// One of a project not trusted never takes the place of the owner's own.
		catalogs = append(catalogs, project...)
	}
	pluginRoot := map[*os.Root]string{}
	for _, p := range plugins {
		pluginRoot[p.root] = p.dir
	}
	for _, source := range catalogs {
		entries, err := fs.ReadDir(source.root.FS(), source.path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if _, exists := paths[name]; exists {
				continue
			}
			path := filepath.Join(source.path, name, "SKILL.md")
			if file, err := source.root.Stat(path); err == nil && file.Mode().IsRegular() {
				paths[name] = skillLocation{root: source.root, path: path, source: source.source, plugin: pluginRoot[source.root]}
			}
		}
	}
	for _, s := range m.foreignSkills() {
		if _, exists := paths[s.name]; exists {
			continue
		}
		if root, err := os.OpenRoot(s.dir); err == nil {
			roots = append(roots, root)
			where := "device "
			if s.inProject {
				where = "project "
			}
			paths[s.name] = skillLocation{root: root, path: "SKILL.md", source: where + s.agent, foreign: true}
		}
	}
	return paths, done, nil
}

// dir is the skill's own folder, and told is its text as Mr. Code reads it.
func (l skillLocation) dir() string { return filepath.Dir(filepath.Join(l.root.Name(), l.path)) }

func (l skillLocation) told(body string) string {
	return "Its folder, for the scripts and files it names: " + l.dir() + "\n" + ownWords(body, l.dir())
}

// otherNames are what other agents' skills call things, in Mr. Code's words.
var otherNames = []struct {
	seen *regexp.Regexp
	mine string
}{
	{regexp.MustCompile(`\bBash( tool\b|\()`), "Bash is run_command"},
	{regexp.MustCompile(`\b(Read|Write|Edit|MultiEdit) tool\b`), "Read, Write and Edit are read_file, write_file and edit_file"},
	{regexp.MustCompile(`\b(Glob|Grep)\b`), "Glob and Grep are find_files and search_files"},
	{regexp.MustCompile(`\bWebFetch\b`), "WebFetch is web_fetch"},
	{regexp.MustCompile(`\bWebSearch\b`), "WebSearch is web_search"},
	{regexp.MustCompile(`\bAskUserQuestion\b`), "AskUserQuestion is ask_owner (a Coder tells Main instead)"},
	{regexp.MustCompile(`\bTodo(Write|Read)\b`), "TodoWrite is todo_list"},
	{regexp.MustCompile(`\b(Task|Agent) tool\b|\bsub-?agents?\b`), "a subagent is consult_specialist, or the Coder"},
	{regexp.MustCompile(`\bSkill tool\b|\bToolSearch\b`), "the Skill tool and ToolSearch are use_skill"},
	{regexp.MustCompile(`\bmcp__\w`), "mcp__server__tool is mcp_server_tool"},
	{regexp.MustCompile(`\$ARGUMENTS\b`), "$ARGUMENTS is what the owner asked"},
	{regexp.MustCompile("(?m)(^|\\s)!`[^`\n]+`"), "!`command` is a command whose output belongs there: run it yourself"},
}

// ownWords gives a skill written for another agent its real folder, and says
// what the names it uses are called here. The file itself is never changed.
func ownWords(body, dir string) string {
	plugin := dir
	if up := filepath.Dir(dir); filepath.Base(up) == "skills" {
		plugin = filepath.Dir(up)
	}
	for name, to := range map[string]string{"CLAUDE_SKILL_DIR": dir, "CLAUDE_PLUGIN_ROOT": plugin} {
		body = regexp.MustCompile(`\$\{`+name+`(:-[^{}]*)?\}|\$`+name+`\b`).ReplaceAllLiteralString(body, to)
	}
	var names []string
	for _, n := range otherNames {
		if n.seen.MatchString(body) {
			names = append(names, n.mine)
		}
	}
	if len(names) > 0 {
		body = "Names in it, in yours: " + strings.Join(names, "; ") + ".\n\n" + body
	}
	return body
}

var blockMark = regexp.MustCompile(`^[>|][-+0-9]*$`)

// skillDescription is the description line of a SKILL.md front matter.
func skillDescription(location skillLocation) string {
	body, err := projectText(location.root, []string{location.path}, false)
	if err != nil {
		return ""
	}
	if len(body) > 4096 {
		body = body[:4096]
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "description:")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" || blockMark.MatchString(value) {
			// The words are on the indented lines below.
			var words []string
			for _, next := range lines[i+1:] {
				if strings.TrimSpace(next) != "" && next[0] != ' ' && next[0] != '\t' {
					break
				}
				words = append(words, strings.Fields(next)...)
			}
			value = strings.Join(words, " ")
		}
		return clipRunes(strings.Trim(value, "\"'"), 300)
	}
	return ""
}

// skillCatalog tells the model which skills exist, so it can load the one a
// task calls for, as other agents do. A project's own skills count only once
// the project is trusted.
func (m *model) skillCatalog() string {
	paths, done, err := m.findSkills()
	defer done()
	if err != nil || len(paths) == 0 {
		return ""
	}
	// Skills are listed one line each, the project's first, then this
	// computer's, then the plugins', up to skills_kb. The rest are named by
	// where they come from, with how many each, and use_skill search finds
	// them: thousands of skills never fill the model's context.
	var names []string
	for name, location := range paths {
		if strings.HasPrefix(location.source, "project") && !m.projectTrusted {
			continue
		}
		names = append(names, name)
	}
	rank := func(l skillLocation) int {
		switch {
		case strings.HasPrefix(l.source, "project"):
			return 0
		case l.foreign:
			return 3
		case l.plugin == "":
			return 1
		}
		return 2
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := paths[names[i]], paths[names[j]]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return names[i] < names[j]
	})
	var lines []string
	rest, size, total := map[string]int{}, 0, 0
	for _, name := range names {
		line := "- " + name
		if d := skillDescription(paths[name]); d != "" {
			line += ": " + d
		}
		if skillsKB > 0 && size+len(line) > skillsKB<<10 {
			from := paths[name].source
			if paths[name].plugin != "" {
				from = "plugin " + pluginLabel(from)
			}
			rest[from]++
			total++
			continue
		}
		size += len(line) + 1
		lines = append(lines, line)
	}
	if total > 0 {
		var labels []string
		for from, n := range rest {
			labels = append(labels, fmt.Sprintf("%s (%d)", from, n))
		}
		sort.Strings(labels)
		lines = append(lines, fmt.Sprintf("\n%d more skills, by where they come from: %s.\nFind one with use_skill {\"search\": \"what the task needs\"}: it lists the matching skills and what each does; then load one by name.", total, strings.Join(labels, ", ")))
	}
	if len(lines) == 0 {
		return ""
	}
	return "Skills on this computer. When a task matches one, load it with use_skill and follow it.\n" + strings.Join(lines, "\n")
}

// pluginLabel is the plugin's name in a source like "plugin pdf@market".
func pluginLabel(source string) string {
	name := strings.TrimPrefix(source, "plugin ")
	name, _, _ = strings.Cut(name, "@")
	return name
}

// matchWords counts how many words of a search begin a word of the text.
func matchWords(words []*regexp.Regexp, text string) int {
	n := 0
	for _, word := range words {
		if word.MatchString(text) {
			n++
		}
	}
	return n
}

func searchWords(query string) (words []*regexp.Regexp) {
	for _, word := range strings.Fields(query) {
		if len(word) > 3 {
			word = strings.TrimSuffix(word, "s")
		}
		words = append(words, regexp.MustCompile(`(?i)(^|[^\pL\pN])`+regexp.QuoteMeta(word)))
	}
	return words
}

type foundThing struct {
	line  string
	score int
}

// bestFirst keeps what matches at least half as well as the best does.
func bestFirst(found []foundThing) []string {
	slices.SortFunc(found, func(a, b foundThing) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.line, b.line))
	})
	var lines []string
	for _, f := range found {
		if 2*f.score < found[0].score {
			break
		}
		lines = append(lines, f.line)
	}
	return lines
}

// searchSkills lists the skills whose name, description or plugin hold the
// words of the query, those with most of them first.
func searchSkills(paths map[string]skillLocation, query string, trusted bool) []string {
	words := searchWords(query)
	var found []foundThing
	for name, location := range paths {
		if strings.HasPrefix(location.source, "project") && !trusted {
			continue
		}
		description := skillDescription(location)
		// A name says what a skill is for: a word in it counts twice.
		if n := matchWords(words, name) + matchWords(words, name+" "+description+" "+location.source); n > 0 {
			found = append(found, foundThing{"- " + name + " (" + location.source + "): " + description, n})
		}
	}
	return bestFirst(found)
}

// searchTools lists the connected servers' tools and the owner's commands
// that hold the words of the query.
func (m *model) searchTools(query string) []string {
	words := searchWords(query)
	var found []foundThing
	add := func(line, text string) {
		if n := matchWords(words, text); n > 0 {
			found = append(found, foundThing{line, n})
		}
	}
	for _, tool := range m.connectedTools() {
		spec := tool.Spec()
		about := oneLine(spec.Description)
		add("- "+spec.Name+" (connected tool, yours to call): "+clipRunes(about, 160), strings.ReplaceAll(spec.Name, "_", " ")+" "+about)
	}
	for _, c := range slashCommands {
		add("- /"+c.Name+" (the owner types it): "+c.Description, c.Name+" "+c.Description)
	}
	return bestFirst(found)
}

// searchOthers names the MCP servers that fit in other agents' settings: they
// carry keys, so they are not Mr. Code's until the owner brings one in.
func (m *model) searchOthers(query string) []string {
	words := searchWords(query)
	var found []foundThing
	for name, server := range discoverMCPHere(m) {
		if n := matchWords(words, name); n > 0 && server.foreign && (!server.inProject || m.projectTrusted) {
			found = append(found, foundThing{"- " + name + " (MCP server, " + agentOf(server.source) + ")", n})
		}
	}
	return bestFirst(found)
}

func (m *model) skills(parts []string) (string, error) {
	if len(parts) == 2 && parts[1] == "off" {
		m.activeSkills = nil
		return "All project skill instructions cleared for this session.", nil
	}
	if len(parts) == 2 && parts[1] == "active" {
		if len(m.activeSkills) == 0 {
			return "No skills turned on by you. The model loads a skill itself when a task calls for it; /skills use <name> turns one on for the whole session.", nil
		}
		lines := []string{"Turned on for this session:"}
		for _, s := range m.activeSkills {
			lines = append(lines, "  • "+strings.SplitN(s, "\n", 2)[0])
		}
		lines = append(lines, "\n/skills off clears them.")
		return strings.Join(lines, "\n"), nil
	}
	paths, done, err := m.findSkills()
	defer done()
	if err != nil {
		return "", err
	}
	switch {
	case len(parts) == 1 || (len(parts) >= 2 && (parts[1] == "list" || parts[1] == "browse")):
		filter := ""
		if len(parts) > 2 {
			filter = strings.ToLower(strings.Join(parts[2:], " "))
		}
		var rows []string
		for name, location := range paths {
			if strings.Contains(strings.ToLower(name+" "+location.source), filter) {
				rows = append(rows, name+" · "+location.source)
			}
		}
		sort.Strings(rows)
		return fmt.Sprintf("%d skills\n%s\n\nThe model loads a skill itself when a task calls for it.\n/skills list [filter] · /skills show <name> · /skills use <name> (on for the whole session) · /skills active · /skills off", len(rows), strings.Join(rows, "\n")), nil
	case len(parts) == 3 && (parts[1] == "show" || parts[1] == "use"):
		location, found := paths[parts[2]]
		if !found {
			return "", fmt.Errorf("skill %q not found; use /skills to list available skills", parts[2])
		}
		body, err := projectText(location.root, []string{location.path}, false)
		if err != nil {
			return "", err
		}
		if parts[1] == "use" {
			if location.plugin != "" {
				body = expandPluginRoot(body, location.plugin)
			}
			body = "Skill " + parts[2] + " (" + location.source + ")\n" + location.told(body)
			// Avoid activating the same skill twice.
			for _, s := range m.activeSkills {
				if s == body {
					return "Already active: " + parts[2] + " · " + location.source, nil
				}
			}
			m.activeSkills = append(m.activeSkills, body)
			if m.busy {
				return "Active from your next turn: " + parts[2] + " · " + location.source, nil
			}
			return "Active for this session: " + parts[2] + " · " + location.source, nil
		}
		return ansi.Strip(body), nil
	default:
		return "", errors.New("use /skills, /skills show <name>, /skills use <name>, /skills active, or /skills off")
	}
}

// skillTool lets the model load a skill from the list it was given.
func (m *model) skillTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "use_skill", Description: "Load a skill by its name from the skills list, and follow it for the task at hand.\n- A skill may name other files in its folder (scripts, references); read one with file, a path relative to the skill's folder.\n- To find what you have for a job (skills, connected tools, commands), send search instead of name.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "file": map[string]any{"type": "string", "description": "Optional: a file in the skill's folder, such as reference.md or scripts/run.py"}, "search": map[string]any{"type": "string", "description": "Words for what the task needs; the best matches come first"}}}},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Name, File, Search string }
			if json.Unmarshal(args, &a) != nil || (a.Name == "" && a.Search == "") {
				return agent.ToolResult{Content: "Send name to load a skill, or search to find one.", IsError: true}, nil
			}
			paths, done, err := m.findSkills()
			defer done()
			if err != nil {
				return agent.ToolResult{}, err
			}
			if a.Name == "" {
				const most = 25
				var said []string
				list := func(title string, found []string) {
					if len(found) == 0 {
						return
					}
					if len(found) > most {
						title += fmt.Sprintf(" (the best %d of %d; more words narrow it)", most, len(found))
						found = found[:most]
					}
					said = append(said, title+":\n"+strings.Join(found, "\n"))
				}
				list("Connected tools and commands", m.searchTools(a.Search))
				list("Skills, to load with use_skill {\"name\": ...}", searchSkills(paths, a.Search, m.projectTrusted))
				list("MCP servers in other agents' settings, not yours yet: the owner brings one in from /mcp, Bring in from other agents. Tell them when one fits", m.searchOthers(a.Search))
				if len(said) == 0 {
					return agent.ToolResult{Content: "Nothing you have matches " + a.Search + ". Try other words, or mcp_servers list for a server to connect."}, nil
				}
				return agent.ToolResult{Content: strings.Join(said, "\n\n")}, nil
			}
			location, ok := paths[a.Name]
			if !ok || (strings.HasPrefix(location.source, "project") && !m.projectTrusted) {
				return agent.ToolResult{Content: "No skill named " + a.Name + " in the skills list.", IsError: true}, nil
			}
			path := location.path
			if a.File != "" {
				path = filepath.Join(filepath.Dir(location.path), filepath.Clean("/" + a.File)[1:])
				rel, err := filepath.Rel(m.root, filepath.Join(location.root.Name(), path))
				if tools.ProtectedName(path) || err == nil && m.project != nil && m.project.Private(filepath.ToSlash(rel)) {
					return agent.ToolResult{Content: "blocked: protected file", IsError: true}, nil
				}
			}
			// The skill's folder is an os.Root, so file can never leave it.
			body, err := projectText(location.root, []string{path}, false)
			if err != nil {
				return agent.ToolResult{Content: "No file " + a.File + " in skill " + a.Name + ": " + err.Error(), IsError: true}, nil
			}
			if location.plugin != "" {
				body = expandPluginRoot(body, location.plugin)
			}
			if a.File != "" {
				if strings.HasSuffix(strings.ToLower(a.File), ".md") {
					body = ownWords(body, location.dir())
				}
				return agent.ToolResult{Content: "Skill " + a.Name + " · " + a.File + "\n\n" + body}, nil
			}
			return agent.ToolResult{Content: "Skill " + a.Name + " (" + location.source + ")\n" + location.told(body)}, nil
		},
	}
}
