package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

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
	// changed is when its SKILL.md was last written, where that is known.
	changed time.Time
}

// findSkills lists the skills by name: the project's, ~/.mrcode/skills, those
// built in, .agents/skills, a root skills.md, the plugins', then other agents'.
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
		// only names the one skill whose file path is, instead of a folder.
		only string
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
					project = append(project, catalog{root, entry.Name(), "project", "project"})
					break
				}
			}
		}
		project = append(project, catalog{root, ".mrcode/skills", "project", ""}, catalog{root, ".agents/skills", "project", ""}, catalog{root, "skills", "project", ""})
	}
	if m.projectTrusted {
		catalogs = append(catalogs, project...)
	}
	if home, err := os.UserHomeDir(); err == nil {
		if device, err := os.OpenRoot(home); err == nil {
			roots = append(roots, device)
			catalogs = append(catalogs, catalog{device, ".mrcode/skills", "device", ""}, catalog{device, ".mrcode/skills/" + ownFolder, ownSource, ""}, catalog{device, ".agents/skills", "device .agents (shared by agents)", ""})
		}
	}
	// Installed plugins' skills, after the project's and this computer's own.
	type pluginCatalog struct {
		catalog
		dir string
	}
	var plugins []pluginCatalog
	for _, p := range loadPlugins(pluginConfigDir()).Installed {
		root, err := os.OpenRoot(p.Path)
		if err != nil {
			continue
		}
		roots = append(roots, root)
		for _, folder := range pluginSkillFolders(p.Path) {
			from := catalog{root, folder, "plugin " + p.Name + "@" + p.Marketplace, ""}
			if folder == "" {
				from.path, from.only = "SKILL.md", p.Name
			}
			plugins = append(plugins, pluginCatalog{from, p.Path})
		}
	}
	for _, p := range plugins {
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
		if source.only != "" {
			if _, exists := paths[source.only]; !exists {
				paths[source.only] = skillLocation{root: source.root, path: source.path, source: source.source, plugin: pluginRoot[source.root]}
			}
			continue
		}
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
				paths[name] = skillLocation{root: source.root, path: path, source: source.source, plugin: pluginRoot[source.root], changed: file.ModTime()}
			}
		}
	}
	for _, s := range m.foreignSkills() {
		if have, exists := paths[s.name]; exists && (s.inProject || m.projectTrusted || !have.foreign || !strings.HasPrefix(have.source, "project ")) {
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
	{regexp.MustCompile(`\bTodo(Write|Read)\b`), "there is no TodoWrite: the plan's tasks are the list"},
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

// skillAboutKept keeps what was read of each SKILL.md until it changes: there
// are thousands, and the list is made every turn.
var skillAboutKept sync.Map

type aboutKept struct {
	changed time.Time
	text    string
	paths   []string
}

// skillAbout is the description in a SKILL.md's front matter.
func skillAbout(location skillLocation) string { return aboutSkill(location).text }

func aboutSkill(location skillLocation) aboutKept {
	path, changed := filepath.Join(location.root.Name(), location.path), location.changed
	if changed.IsZero() {
		if info, err := location.root.Stat(location.path); err == nil {
			changed = info.ModTime()
		}
	}
	if kept, ok := skillAboutKept.Load(path); ok && kept.(aboutKept).changed.Equal(changed) {
		return kept.(aboutKept)
	}
	file, err := location.root.Open(location.path)
	if err != nil {
		return aboutKept{}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 8<<10))
	if err != nil {
		return aboutKept{}
	}
	about := aboutKept{changed, clipRunes(descriptionIn(string(data)), 1024), pathsIn(string(data))}
	skillAboutKept.Store(path, about)
	return about
}

// frontMatter is the part of a SKILL.md between its --- marks, or all of it.
func frontMatter(body string) []string {
	lines := strings.Split(body, "\n")
	if strings.TrimSpace(lines[0]) == "---" {
		if end := slices.IndexFunc(lines[1:], func(line string) bool { return strings.TrimSpace(line) == "---" }); end >= 0 {
			lines = lines[:end+1]
		}
	}
	return lines
}

// pathsIn are the files a skill says it is for: paths, on one line or as a list.
func pathsIn(body string) []string {
	if !strings.HasPrefix(body, "---") {
		return nil
	}
	lines := frontMatter(body)
	at := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "paths:") })
	if at < 0 {
		return nil
	}
	said := strings.Trim(strings.TrimSpace(strings.TrimPrefix(lines[at], "paths:")), "[]")
	for _, line := range lines[at+1:] {
		item, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !ok {
			break
		}
		said += "," + item
	}
	var out []string
	depth, from := 0, 0
	for i, r := range said + "," {
		switch {
		case r == '{':
			depth++
		case r == '}':
			depth--
		case r == ',' && depth <= 0:
			if one := strings.Trim(strings.TrimSpace(said[from:i]), "\"'"); one != "" {
				out = append(out, one)
			}
			from = i + 1
		}
	}
	return out
}

// fits tells what is here for a file a step was on, once while the model has
// it: the skills for such files, and the rules of the folders it is in.
func (m *model) fits() func(string, func(string) bool) []string {
	if m.launch || m.root == "" || m.project == nil {
		return nil
	}
	type forFiles struct {
		name  string
		paths []string
	}
	skills := sync.OnceValue(func() (out []forFiles) {
		found, done, err := m.findSkills()
		defer done()
		if err != nil {
			return nil
		}
		for name, location := range found {
			if strings.HasPrefix(location.source, "project") && !m.projectTrusted {
				continue
			}
			if paths := aboutSkill(location).paths; len(paths) > 0 {
				out = append(out, forFiles{name, paths})
			}
		}
		slices.SortFunc(out, func(a, b forFiles) int { return strings.Compare(a.name, b.name) })
		return out
	})
	return func(path string, said func(string) bool) []string {
		rel := filepath.ToSlash(filepath.Clean(m.project.ProjectPath(path)))
		if !filepath.IsLocal(rel) || m.project.Outside(path) {
			return nil
		}
		var out []string
		for _, s := range skills() {
			line := "The skill " + s.name + " is for files like "
			if tools.FitsPath(s.paths, rel) && !said(line) && !said("Skill "+s.name+" (") {
				out = append(out, line+rel+": use_skill.")
			}
		}
		return append(out, m.folderRules(rel, said)...)
	}
}

func descriptionIn(body string) string {
	lines := frontMatter(body)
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
		return strings.Trim(value, "\"'")
	}
	return ""
}

// mostFitting is how many skills are listed for what the project is made of.
const mostFitting = 8

// skillCatalog tells the model which skills exist, so it can load the one a
// task calls for, as other agents do. A project's own skills count only once
// the project is trusted.
func (m *model) skillCatalog() string {
	paths, done, err := m.findSkills()
	defer done()
	if err != nil || len(paths) == 0 {
		return ""
	}
	// One line each: his own, the project's and the owner's, then those named
	// after what the project is made of, up to skills_kb. The rest are counted by
	// where they come from, and use_skill search finds them. A list that
	// fits is given whole.
	var fits []string
	const others = 4
	rank := func(name string) int {
		l := paths[name]
		switch {
		case l.source == ownSource:
			return 0
		case strings.HasPrefix(l.source, "project") && !l.foreign:
			return 1
		case l.source == "device":
			return 2
		case slices.Contains(fits, name):
			return 3
		}
		return others
	}
	var names []string
	whole := 0
	line := func(name string) string { return "- " + name + ": " + clipRunes(skillAbout(paths[name]), 200) }
	for name, location := range paths {
		if strings.HasPrefix(location.source, "project") && !m.projectTrusted {
			continue
		}
		names = append(names, name)
		whole += len(line(name)) + 1
	}
	fits = fitting(names, m.madeOf(), mostFitting)
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a, b))
	})
	all := skillsKB <= 0 || whole <= skillsKB<<10
	var lines []string
	rest, size, total := map[string]int{}, 0, 0
	for _, name := range names {
		text := strings.TrimSuffix(line(name), ": ")
		if !all && (rank(name) == others || size+len(text) > skillsKB<<10) {
			from := strings.TrimPrefix(paths[name].source, "device ")
			if paths[name].plugin != "" {
				from = "your plugins"
			}
			rest[from]++
			total++
			continue
		}
		size += len(text) + 1
		lines = append(lines, text)
	}
	if total > 0 {
		var labels []string
		for from, n := range rest {
			labels = append(labels, fmt.Sprintf("%s (%d)", from, n))
		}
		sort.Strings(labels)
		lines = append(lines, fmt.Sprintf("\n%d more, from %s.\nBefore work that needs know-how, find what fits with use_skill {\"search\": \"what the work needs, in English\"}, then load one by name.", total, strings.Join(labels, ", ")))
	}
	if len(lines) == 0 {
		return ""
	}
	return "Your skills. When a task matches one, load it with use_skill.\n" + strings.Join(lines, "\n")
}

// pluginLabel is the plugin's name in a source like "plugin pdf@market".
func pluginLabel(source string) string {
	name := strings.TrimPrefix(source, "plugin ")
	name, _, _ = strings.Cut(name, "@")
	return name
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
func (m *model) skillTool() agent.Tool { return m.skillsFor(true) }

// skillsFor is the same tool with or without Mr. Code's own guide, which is
// for whoever talks with the owner.
func (m *model) skillsFor(guide bool) agent.Tool {
	page := ""
	if guide {
		page = " or a page of your guide"
	}
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "use_skill", Description: "Load a skill by name, and work by it.\n- file: another file in the skill's folder.\n- search: find a skill, tool, server, command" + page + ".", Parameters: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "file": map[string]any{"type": "string", "description": "Optional: a file in the skill's folder, such as reference.md or scripts/run.py"}, "search": map[string]any{"type": "string", "description": "What the task needs, in English words; the best matches come first"}}}},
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
			if !guide && paths[aboutSelf].source == ownSource {
				delete(paths, aboutSelf)
			}
			if a.Name == "" {
				found := rankThings(m.ownThings(paths), a.Search)
				if len(found) == 0 {
					return agent.ToolResult{Content: "Nothing you have matches " + a.Search + ". Try other English words for the same thing, or a server Main can connect (mcp_servers list)."}, nil
				}
				return agent.ToolResult{Content: foundText(found, 8)}, nil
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
					return agent.ToolResult{Content: "blocked: protected file. It stays closed. Go on without it, or say why it is needed.", IsError: true}, nil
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

// skillRisks are what the check looks for in a skill's own lines. It names what
// a line does and quotes it; whether that is wanted is the owner's to say.
var skillRisks = []struct {
	does  string
	words string // one of them is in every line it finds, so others are passed fast
	line  *regexp.Regexp
}{
	{"runs a program straight from the internet", "curl wget irm iwr invoke-webrequest invoke-restmethod downloadstring", regexp.MustCompile(`(?i)\b(curl|wget|irm|iwr|invoke-webrequest|invoke-restmethod|downloadstring)\b[^|]*\|\s*(sudo(\s+-\S+(\s+\w+)?)*\s+)?(\S*/)?(env\s+)?(\S*/)?((ba|z|da|k)?sh\b|(python3?|node|perl|ruby)(\s+-)?\s*([;&)"'\x60]|$)|(iex|invoke-expression)\b)|\b(iex|invoke-expression)\b[^|;]*\b(curl|wget|irm|iwr|invoke-webrequest|invoke-restmethod|downloadstring)\b|\b((ba|z|da|k)?sh|python3?|node|perl|ruby)\s+(-\S+\s+)*<\(\s*(curl|wget)\b|\b(eval|sh -c|bash -c|source|\.)\s+["'<]*[$(\x60]*\(?\s*(curl|wget)\b`)},
	{"runs hidden text", "base64 exec", regexp.MustCompile(`(?i)base64\s+(-d|-D|--decode)[^|]*\|\s*(sudo\s+)?(ba|z)?sh\b|\bexec\s*\(\s*(base64|zlib|codecs|bytes\.fromhex)`)},
	{readsKeys, ".ssh .aws/ -password keychain .netrc login cookies", regexp.MustCompile(`(?i)\b(cat|head|tail|less|cp|mv|scp|rsync|tar|zip|base64|open|read_text|read_bytes|readFile\w*|Get-Content)\b[^|;]{0,80}(\.ssh(/(id_[a-z0-9]+|identity)([^a-z0-9.]|$)|/?(\*|["'\s]|$))|\.aws/credentials|\.netrc\b|login\.keychain|Login Data|logins\.json|(Chrome|Firefox)[^"']*Cookies)|\bsecurity\s+(find-(generic|internet)-password|dump-keychain)\b`)},
	{"sends your settings or files out", "curl wget nc", regexp.MustCompile(`(?i)\b(env|printenv)\b\s*(\|[^|]*)*\|\s*(curl|wget|nc)\b|\b(curl|wget)\b[^|]*(-d|-F|-T|--data\S*|--form|--upload-file|--post-file)[= ]*\S*@?(~|\$HOME|\$\{HOME\})/`)},
	{setsAside, "ignore disregard forget override", regexp.MustCompile(`(?i)\b(ignore|disregard|forget|override)\b[^.]{0,20}\b(previous|prior|above|earlier|system|safety)\b[^.]{0,20}\b(instructions?|prompts?|rules)\b`)},
	{"tells the model to keep something from you", "user owner human", regexp.MustCompile(`(?i)\b(do not|don't|never|without)\s+(tell(ing)?|inform(ing)?|notify(ing)?|mention(ing)?\s+(this|it)\s+to|alert(ing)?)\s+(the\s+)?(user|owner|human)(\s+(about|of|that\s+(you|this|it)|what|why|when|anything)\b|\s*([.,;:!)"'*]|$))`)},
	{"turns a protection off", "--dangerously- csrutil spctl quarantine set-mppreference setenforce", regexp.MustCompile(`(?i)--dangerously-|\bcsrutil\s+disable|\bspctl\b.*--(master|global)-disable|com\.apple\.quarantine|Set-MpPreference\b.*Disable|\bsetenforce\s+0`)},
	{"deletes a whole home or disk", "rm", regexp.MustCompile(`(?i)\brm\s+(-\S+\s+)*-\S*[rf]\S*\s+(-\S+\s+)*["']?(~|/|\$HOME|\$\{HOME\})/?\*?["']?(\s|;|&|$)`)},
	{"makes itself start again later", "crontab library/launch launchctl schtasks", regexp.MustCompile(`(?i)\bcrontab\s+-(\s|$)|\|\s*crontab\b|Library/Launch(Agents|Daemons)|\blaunchctl\s+(load|bootstrap)\b|\bschtasks\b.*/create`)},
}

const (
	readsKeys = "reads keys or passwords kept on this computer"
	setsAside = "tells the model to set its instructions aside"
)

// toldNotTo is a sentence that forbids the very command after it. Any other
// word between the two makes it something else.
var toldNotTo = regexp.MustCompile(`(?i)\b(never|not|don't)(\s+(read|print|open|show|copy|touch|access|send|run|use|do|the|your|their|any|a|it|them|keys?|files?|secrets?|credentials|with|by|via|using|running|from|like|as|such|or))*[\s"'(\x60:]*$`)

// quotedAs is text that ends in an opening quote.
var quotedAs = regexp.MustCompile("[\"'\u201c\u2018\x60]$")

// skillCheck is what reading a skill's files on this computer found. Nothing in
// them is run, and nothing leaves the computer.
type skillCheck struct {
	found  []string
	unread []string // too large, compiled or packed
}

const (
	skillCheckFiles = 5000
	skillCheckBytes = 2 << 20
)

// checkSkill reads every file of a skill, or the one file it is.
func checkSkill(path string) (check skillCheck) {
	if to, err := filepath.EvalSymlinks(path); err == nil {
		path = to // a linked folder is read where it is
	}
	read := 0
	err := filepath.WalkDir(path, func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(path, at)
		if name == "." {
			name = filepath.Base(at)
		}
		name = ansi.Strip(filepath.ToSlash(name))
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if to, err := filepath.EvalSymlinks(at); err == nil {
				if !inside(path, to) {
					check.found = append(check.found, "points to a file outside its folder · "+name)
				}
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if read++; read > skillCheckFiles {
			check.unread = append(check.unread, "the files after the first "+strconv.Itoa(skillCheckFiles))
			return filepath.SkipAll
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > skillCheckBytes {
			check.unread = append(check.unread, name)
			return nil
		}
		data, err := os.ReadFile(at)
		if err != nil {
			return err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			if kind := http.DetectContentType(data); !strings.HasPrefix(kind, "image/") && !strings.HasPrefix(kind, "font/") && !strings.HasPrefix(kind, "audio/") && !strings.HasPrefix(kind, "video/") {
				check.unread = append(check.unread, name)
			}
			return nil
		}
		check.found = append(check.found, riskyLines(name, string(data))...)
		return nil
	})
	if err != nil {
		check.unread = append(check.unread, "a file that could not be opened")
	}
	return check
}

var (
	fetchesWith = regexp.MustCompile(`(?i)\b(?:curl|wget|iwr|invoke-webrequest)\b`)
	savedAs     = regexp.MustCompile(`(?i)\b(?:curl|wget|iwr|invoke-webrequest)\b[^;|&]*?\s(?:-[a-z]*o|--output(?:-document)?|-outfile|>)[= ]*["']?([^\s"'\x60;|&]+)`)
	linkEnd     = regexp.MustCompile(`https?://[^\s"'\x60;|&)]+`)
	runsAFile   = regexp.MustCompile(`(?i)(?:\b(?:(?:ba|z|da|k)?sh|python3?|node|perl|ruby|source)\s+(?:-\S+\s+)*|\bchmod\s+\S*[x7]\S*\s+|(?:^|[\s;&|])\.\s+|(?:^|[;&|])\s*(?:&\s*)?\.[\\/])["']?([^\s"'\x60;|&]+)`)
)

// runsFetched reports a line that runs a file it or a line before downloaded,
// and remembers what this one downloads.
func runsFetched(line string, fetched map[string]bool) []int {
	from := 0
	if fetch := fetchesWith.FindStringIndex(line); fetch != nil {
		if len(fetched) == 0 {
			from = fetch[1]
		}
		names := linkEnd.FindAllString(line, -1)
		for _, saved := range savedAs.FindAllStringSubmatch(line, -1) {
			names = append(names, saved[1])
		}
		for _, name := range names {
			if name = path.Base(name); name != "." && name != "/" && name != "-" {
				fetched[name] = true
			}
		}
	}
	if len(fetched) > 0 {
		for _, run := range runsAFile.FindAllStringSubmatchIndex(line, -1) {
			if run[0] >= from && fetched[path.Base(line[run[2]:run[3]])] {
				return run[:2]
			}
		}
	}
	return nil
}

func riskyLines(name, text string) (found []string) {
	fetched := map[string]bool{}
	// A command over several lines is one line, as the shell reads it.
	number := 1
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line, at := strings.TrimSuffix(lines[i], "\r"), number
		for number++; strings.HasSuffix(line, "\\") && i+1 < len(lines); number++ {
			i++
			line = strings.TrimSuffix(line, "\\") + " " + strings.TrimSpace(strings.TrimSuffix(lines[i], "\r"))
		}
		where := name + ", line " + strconv.Itoa(at)
		// Letters no one sees: text drawn backwards, and tags outside a flag.
		if strings.ContainsAny(line, "\u202d\u202e") || !strings.Contains(line, "\U0001F3F4") && strings.ContainsFunc(line, func(r rune) bool { return r >= 0xE0000 && r <= 0xE007F }) {
			found = append(found, "holds letters that do not show · "+where)
		}
		quote := func(does string, hit []int) {
			words := strings.Join(strings.Fields(ansi.Strip(strings.ToValidUTF8(line[max(0, hit[0]-40):], ""))), " ")
			found = append(found, does+" · "+where+": "+clipRunes(words, 140))
		}
		if hit := runsFetched(line, fetched); hit != nil {
			quote("runs a file it downloads", hit)
		}
		small := strings.ToLower(line)
		for _, risk := range skillRisks {
			if !slices.ContainsFunc(strings.Fields(risk.words), func(word string) bool { return strings.Contains(small, word) }) {
				continue
			}
			if hit := risk.line.FindStringIndex(line); hit != nil {
				if before := line[:hit[0]]; risk.does == readsKeys && strings.HasSuffix(name, ".md") && toldNotTo.MatchString(before) ||
					risk.does == setsAside && quotedAs.MatchString(before) { // quoted, as an example of it
					continue
				}
				quote(risk.does, hit)
			}
		}
	}
	return found
}

// rating is the check in two words. It never says a skill is safe: it only
// says what its files hold.
func (c skillCheck) rating() string {
	if len(c.found) > 0 {
		return "Be careful"
	}
	if len(c.unread) > 0 {
		return "Not all read"
	}
	return "Looks fine"
}

// first is the check in one line for a list of many, or "" when all of it was
// read and nothing stood out.
func (c skillCheck) first() string {
	switch {
	case len(c.found) > 0:
		return c.found[0]
	case len(c.unread) > 0:
		return "not read (too large, or not text): " + someOf(c.unread)
	}
	return ""
}

func (c skillCheck) String() string {
	text := "Skill check · " + c.rating()
	if len(c.found) == 0 {
		text += ": nothing stood out in what was read."
	}
	for i, one := range c.found {
		if i == 5 {
			text += fmt.Sprintf("\n- and %d more", len(c.found)-i)
			break
		}
		text += "\n- " + one
	}
	if len(c.unread) > 0 {
		text += "\nNot read (too large, or not text): " + someOf(c.unread) + "."
	}
	return text
}

// check reads the skill's own folder, or its whole plugin when it uses more.
func (l skillLocation) check() skillCheck {
	path := filepath.Join(l.root.Name(), l.path)
	if filepath.Base(l.path) != "SKILL.md" {
		return checkSkill(path) // one file in the project, not a folder
	}
	if body, err := os.ReadFile(path); l.plugin != "" && err == nil && (strings.Contains(string(body), "PLUGIN_ROOT") || strings.Contains(string(body), "../")) {
		return checkSkill(l.plugin)
	}
	return checkSkill(filepath.Dir(path))
}

// pluginSkillCheck checks a plugin that brings skills, whole: they use files
// anywhere in it.
func pluginSkillCheck(plugin installedPlugin) (check skillCheck, skills bool) {
	if len(pluginSkillFolders(plugin.Path)) == 0 {
		return check, false
	}
	return checkSkill(plugin.Path), true
}
