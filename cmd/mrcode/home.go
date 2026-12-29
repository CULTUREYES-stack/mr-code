package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// mrcodeHome is Mr. Code's own folder, as other agents have theirs
// (~/.claude, ~/.codex): mcp.json for his servers, skills/ and plugins/.
func mrcodeHome() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".mrcode")
}

// mcpFile is his servers, in the shape every server's page gives:
// {"mcpServers": {"name": {"type": "http", "url": …, "headers": {…}}}}.
func mcpFile() string {
	if home := mrcodeHome(); home != "" {
		return filepath.Join(home, "mcp.json")
	}
	return ""
}

// legacyMCPDir is where 1.3 kept one file per server.
func legacyMCPDir() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "mcps")
}

// mcpFileEntry is a server as mcp.json writes it. Keys are never written:
// a setting or header holds ${NAME}, and the key itself is in the
// credential store.
type mcpFileEntry struct {
	Type              string            `json:"type,omitempty"`
	URL               string            `json:"url,omitempty"`
	Command           string            `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	BearerTokenEnvVar string            `json:"bearer_token_env_var,omitempty"`
	Needs             []string          `json:"needs,omitempty"`
	Here              bool              `json:"here,omitempty"`
	From              string            `json:"from,omitempty"`
	Source            string            `json:"source,omitempty"`
}

func fileEntry(p mcpProfile) mcpFileEntry {
	e := mcpFileEntry{URL: p.URL, Env: onlyReferences(p.Env), Headers: onlyReferences(p.Headers), BearerTokenEnvVar: p.TokenEnv, Needs: p.Needs, Here: p.Here, From: p.From, Source: p.Source}
	if len(p.Command) > 0 {
		e.Command, e.Args = p.Command[0], p.Command[1:]
	}
	switch {
	case p.URL != "" && p.Transport == "sse":
		e.Type = "sse"
	case p.URL != "":
		e.Type = "http"
	default:
		e.Type = "stdio"
	}
	if p.Source != "" {
		// Read again from its own config at each connect.
		e.Env, e.Headers = nil, nil
	}
	return e
}

var mcpFileLock sync.Mutex

// readMCPFile is the whole file, each server as written, so a change to one
// keeps the others, and any field the owner added, exactly as they are.
func readMCPFile() (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	top, servers := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	data, err := os.ReadFile(mcpFile())
	if errors.Is(err, os.ErrNotExist) {
		return top, servers, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return top, servers, nil
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, errors.New(mcpFile() + " is not valid JSON: " + err.Error())
	}
	if raw, ok := top["mcpServers"]; ok {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, nil, errors.New(mcpFile() + ": mcpServers is not a list of servers")
		}
	}
	return top, servers, nil
}

func writeMCPFile(top, servers map[string]json.RawMessage) error {
	if mcpFile() == "" {
		return errors.New("no home folder on this computer")
	}
	raw, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	top["mcpServers"] = raw
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	return writeState(mcpFile(), append(data, '\n'), false)
}

// changeMCPFile sets one server, or takes it out when entry is nil.
func changeMCPFile(name string, entry *mcpFileEntry) error {
	mcpFileLock.Lock()
	defer mcpFileLock.Unlock()
	migrateMCPFile()
	top, servers, err := readMCPFile()
	if err != nil {
		return err
	}
	if entry == nil {
		if _, ok := servers[name]; !ok {
			return os.ErrNotExist
		}
		delete(servers, name)
	} else {
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if old, ok := servers[name]; ok {
			if same, merged := keepOwnersFields(old, raw); same {
				return nil
			} else if merged != nil {
				raw = merged
			}
		}
		servers[name] = raw
	}
	return writeMCPFile(top, servers)
}

// migrateMCPFile brings the servers 1.3 kept, one file each, into mcp.json
// once; those files are left as they were, for a 1.3 still running, and a
// mark there says they came in, so a server removed later never returns.
func migrateMCPFile() {
	if _, err := os.Stat(mcpFile()); err == nil || mcpFile() == "" {
		return
	}
	mark := filepath.Join(legacyMCPDir(), "moved-to-mrcode.txt")
	if _, err := os.Stat(mark); err == nil {
		return
	}
	files, _ := os.ReadDir(legacyMCPDir())
	servers := map[string]json.RawMessage{}
	for _, file := range files {
		name, isJSON := strings.CutSuffix(file.Name(), ".json")
		if !isJSON || !mcpAlias.MatchString(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(legacyMCPDir(), file.Name()))
		var profile mcpProfile
		if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &profile) != nil {
			continue
		}
		if raw, err := json.Marshal(fileEntry(profile)); err == nil {
			servers[name] = raw
		}
	}
	if len(servers) > 0 && writeMCPFile(map[string]json.RawMessage{}, servers) == nil {
		_ = os.WriteFile(mark, []byte("These servers are in "+mcpFile()+" now.\n"), 0600)
	}
}

// sharedMCP is the owner's servers, from mcp.json.
func sharedMCP() map[string]mcpProfile {
	mcpFileLock.Lock()
	migrateMCPFile()
	_, servers, err := readMCPFile()
	mcpFileLock.Unlock()
	out := map[string]mcpProfile{}
	if err != nil {
		logEvent("mcp", "mcp.json not read", err)
		return out
	}
	var keyed []string
	for name, raw := range servers {
		var entry mcpConfigEntry
		if !mcpAlias.MatchString(name) || json.Unmarshal(raw, &entry) != nil || entry.Disabled || entry.Enabled != nil && !*entry.Enabled {
			continue
		}
		if profile, ok := entry.profile(); ok {
			profile.Needs, profile.Here, profile.From, profile.Source = entry.Needs, entry.Here, entry.From, entry.Source
			out[name] = profile
			if _, keys := splitKeys(profile); len(keys) > 0 {
				keyed = append(keyed, name)
			}
		}
	}
	// A key the owner wrote into the file goes to the credential store, and
	// ${NAME} takes its place; where the store cannot keep it, it stays.
	for _, name := range keyed {
		own, keys := splitKeys(out[name])
		if keepMCPKeys(name, keys) == nil && saveSharedMCP(name, own) == nil {
			out[name] = own
		}
	}
	return out
}

// listedMCP is one server of the owner's list, also one switched off in it.
func listedMCP(name string) (mcpProfile, bool) {
	mcpFileLock.Lock()
	defer mcpFileLock.Unlock()
	_, servers, _ := readMCPFile()
	var entry mcpConfigEntry
	if json.Unmarshal(servers[name], &entry) != nil {
		return mcpProfile{}, false
	}
	return entry.profile()
}

func saveSharedMCP(name string, profile mcpProfile) error {
	// A new address leaves no sign-in to the old one behind.
	if old, ok := listedMCP(name); ok && strings.TrimRight(old.URL, "/") != strings.TrimRight(profile.URL, "/") {
		address, _ := signInAddress(name, old)
		if err := forgetUnused(address, name, mcpCopies(name, "")); err != nil {
			return errors.New("the sign-in to its old address could not be taken off this computer: " + err.Error())
		}
	}
	entry := fileEntry(profile)
	return changeMCPFile(name, &entry)
}

// legacyPluginsDir is where 1.3 kept the plugins it installed.
func legacyPluginsDir() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "plugins")
}

// moveToHome brings what 1.3 kept in its settings folder into ~/.mrcode,
// once. The servers are copied into mcp.json. The plugins stay where they
// are, so a Mr. Code still running keeps them; ~/.mrcode/plugins leads there.
func moveToHome() {
	home, legacy := mrcodeHome(), legacyPluginsDir()
	if home == "" || legacy == "" {
		return
	}
	mcpFileLock.Lock()
	migrateMCPFile()
	mcpFileLock.Unlock()
	target := filepath.Join(home, "plugins")
	if _, err := os.Lstat(target); err == nil {
		return
	}
	if _, err := os.Stat(legacy); err != nil {
		return
	}
	if os.MkdirAll(home, 0700) == nil {
		// Where links need rights the owner lacks, pluginsDir uses the old folder.
		_ = os.Symlink(legacy, target)
	}
}

// otherSkillFolders are where other agents keep skills, their plugins
// included. Mr. Code reads those skills where they are; the owner can also
// copy one into his own folder.
var otherSkillFolders = []struct{ path, agent string }{
	{".claude/skills", "Claude Code"}, {".codex/skills", "Codex"}, {".cursor/skills", "Cursor"},
	{".gemini/skills", "Gemini CLI"}, {".config/opencode/skills", "OpenCode"}, {".opencode/skills", "OpenCode"},
	{".github/skills", "GitHub Copilot"}, {".cline/skills", "Cline"}, {".goose/skills", "Goose"},
	{".hermes/skills", "Hermes"},
	{".claude/plugins/synced", "Claude Code"}, {".claude/plugins/cache", "Claude Code"}, {".codex/plugins/cache", "Codex"},
}

type otherSkill struct {
	name, dir, agent string
	inProject        bool
}

// otherSkillsKept keeps what was found for a moment: a search asks again and
// again, and the folders hold thousands of files.
var otherSkillsKept struct {
	sync.Mutex
	at   time.Time
	key  string
	list []otherSkill
}

const keepOtherSkills = 5 * time.Second

// foreignSkills is every skill in other agents' folders, in this project and
// on this computer. Of two with one name in one place, the newer stands.
func (m *model) foreignSkills() []otherSkill {
	home, _ := os.UserHomeDir()
	project := m.root
	if m.launch || project == home {
		project = ""
	}
	kept := &otherSkillsKept
	kept.Lock()
	defer kept.Unlock()
	if key := project + "\x00" + home; kept.key != key || time.Since(kept.at) > keepOtherSkills {
		kept.key, kept.at, kept.list = key, time.Now(), nil
		for _, base := range []string{project, home} {
			if base == "" {
				continue
			}
			for _, folder := range otherSkillFolders {
				found := map[string]time.Time{}
				at := map[string]string{}
				skillsUnder(filepath.Join(base, filepath.FromSlash(folder.path)), 7, func(dir string, changed time.Time) {
					name := filepath.Base(dir)
					if _, known := at[name]; !known || changed.After(found[name]) {
						at[name], found[name] = dir, changed
					}
				})
				for _, name := range slices.Sorted(maps.Keys(at)) {
					if !slices.ContainsFunc(kept.list, func(s otherSkill) bool { return s.name == name && s.inProject == (base == project) }) {
						kept.list = append(kept.list, otherSkill{name, at[name], folder.agent, base == project})
					}
				}
			}
		}
	}
	return slices.Clone(kept.list)
}

// skillsUnder calls found for each skill folder below dir, a linked one too.
func skillsUnder(dir string, deep int, found func(dir string, changed time.Time)) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
			continue
		}
		at := filepath.Join(dir, entry.Name())
		if info, err := os.Stat(filepath.Join(at, "SKILL.md")); err == nil && info.Mode().IsRegular() {
			found(at, info.ModTime())
		} else if entry.IsDir() && deep > 1 {
			skillsUnder(at, deep-1, found)
		}
	}
}

// otherAgentsSkills is every skill of other agents that Mr. Code has no copy
// of in his own folders.
func (m *model) otherAgentsSkills() []otherSkill {
	own := map[string]bool{}
	if paths, done, err := m.findSkills(); err == nil {
		for name, location := range paths {
			own[name] = !location.foreign
		}
		done()
	}
	return slices.DeleteFunc(m.foreignSkills(), func(s otherSkill) bool { return own[s.name] })
}

// bringSkill copies a skill folder into Mr. Code's own: the project's
// .mrcode/skills for a project's, else ~/.mrcode/skills. Links in it are
// left out, so nothing outside the folder comes along.
func (m *model) bringSkill(s otherSkill) error {
	target := filepath.Join(mrcodeHome(), "skills", s.name)
	if s.inProject {
		target = filepath.Join(m.root, ".mrcode", "skills", s.name)
	}
	if _, err := os.Lstat(target); err == nil {
		return errors.New(s.name + " is in " + filepath.Dir(target) + " already")
	}
	from, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		return err
	}
	tmp := target + ".incoming"
	_ = os.RemoveAll(tmp)
	err = filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		to := filepath.Join(tmp, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0700)
		case d.Type().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			return os.WriteFile(to, data, 0600|info.Mode()&0700) // a script stays one
		}
		return nil
	})
	if err == nil {
		err = os.Rename(tmp, target)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
	}
	return err
}

// agentOf names the agent a config file belongs to, for the owner to read.
func agentOf(source string) string {
	for _, known := range []struct{ part, agent string }{
		{".claude", "Claude Code"}, {".mcp.json", "Claude Code"}, {".codex", "Codex"}, {".cursor", "Cursor"},
		{".vscode", "VS Code"}, {"opencode", "OpenCode"}, {".copilot", "GitHub Copilot"}, {".gemini", "Gemini CLI"},
	} {
		if strings.Contains(filepath.ToSlash(source), known.part) {
			return known.agent
		}
	}
	return filepath.Base(source)
}

// importServersMenu lists other agents' servers that Mr. Code does not
// have: a pick brings one into his own mcp.json, its keys into the
// credential store, and connects it.
func (m *model) importServersMenu() {
	discovered := discoverMCPHere(m)
	shared := sharedMCP()
	var names []string
	for name, server := range discovered {
		if _, own := shared[name]; server.foreign && !own {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		m.mcpNotice("MCP servers", "Every server in other agents' settings is in Mr. Code's list already.")
		return
	}
	bring := func(picked []string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd {
			var cmds []tea.Cmd
			for _, name := range picked {
				cmds = append(cmds, m.bringServer(name, discovered[name]))
			}
			return tea.Batch(cmds...)
		}
	}
	items := []menuItem{{label: "Bring in all " + tasksWordAs(len(names), "server"), detail: "each goes in " + mcpFile() + " and connects, in every project", pick: bring(names)}}
	for _, name := range names {
		server := discovered[name]
		detail := server.where()
		if server.inProject {
			detail += " · this project's settings"
		}
		items = append(items, menuItem{label: name, detail: detail, group: agentOf(server.source), state: "available", pick: bring([]string{name})})
	}
	m.openMenu("Servers in other agents' settings", items)
}

// bringServer makes another agent's server Mr. Code's own, as /mcp add does.
func (m *model) bringServer(name string, server discoveredMCP) tea.Cmd {
	own, keys := splitKeys(server.mcpProfile)
	own.From, own.Source = server.source, ""
	if err := keepMCPKeys(name, keys); err != nil {
		own.keys = keys
		m.mcpNotice("MCP servers", "This computer's credential store did not keep "+name+"'s key ("+err.Error()+"): it holds for this session only.")
	}
	if err := saveSharedMCP(name, own); err != nil {
		m.mcpNotice("MCP servers", name+" not brought in: "+err.Error())
		return nil
	}
	if _, ok := m.mcpClients[name]; ok {
		return nil
	}
	return m.startMCP(name, own)
}

// importSkillsMenu lists other agents' skills Mr. Code has no copy of: a pick
// copies one into his own skills folder.
func (m *model) importSkillsMenu() {
	found := m.otherAgentsSkills()
	if len(found) == 0 {
		m.addBlock("notice", "Skills", "Mr. Code has his own copy of every skill in other agents' folders.")
		return
	}
	bring := func(picked []otherSkill) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd {
			var done, failed, careful []string
			for _, s := range picked {
				if err := m.bringSkill(s); err != nil {
					failed = append(failed, s.name+": "+err.Error())
					continue
				}
				done = append(done, s.name)
				if check := checkSkill(s.dir); len(check.found) > 0 {
					careful = append(careful, s.name+": "+check.found[0])
				}
			}
			body := ""
			if len(done) > 0 {
				body = "Brought in " + tasksWordAs(len(done), "skill") + ", Mr. Code's own now: the model loads one when a task calls for it."
				if len(done) <= 12 {
					body += "\n- " + strings.Join(done, "\n- ")
				}
				if len(careful) > 0 {
					body += "\nSkill check · Be careful with:\n- " + strings.Join(careful, "\n- ")
				} else {
					body += "\nSkill check · Looks fine: nothing in the files stood out."
				}
			}
			if len(failed) > 0 {
				body = strings.TrimSpace(body + "\nNot brought in:\n- " + strings.Join(failed, "\n- "))
			}
			m.addBlock("notice", "Skills", body)
			return nil
		}
	}
	items := []menuItem{{label: "Bring in all " + tasksWordAs(len(found), "skill"), detail: "copied into ~/.mrcode/skills (a project's into its .mrcode/skills)", pick: bring(found)}}
	var all []menuItem
	for _, s := range found {
		where := "On this computer · " + s.agent
		if s.inProject {
			where = "In this project · " + s.agent
		}
		all = append(all, menuItem{label: s.name, detail: s.dir, group: where, state: "available", pick: bring([]otherSkill{s})})
	}
	sortGroups(all)
	m.byGroup("Skills in other agents' folders", items, all, "skill")
}

// mcpFileProblem says why mcp.json cannot be read, so the owner and the
// model see it rather than servers that vanish.
func mcpFileProblem() string {
	mcpFileLock.Lock()
	defer mcpFileLock.Unlock()
	if _, _, err := readMCPFile(); err != nil {
		return "Mr. Code's server list could not be read, so its servers are not connected: " + err.Error()
	}
	return ""
}

// serversProblem says which of the files Mr. Code's servers come from cannot
// be read: the owner's list, or this project's own.
func (m *model) serversProblem() string {
	problem := mcpFileProblem()
	if m.launch || m.root == "" {
		return problem
	}
	data, err := os.ReadFile(filepath.Join(m.root, ".mrcode", "mcp.json"))
	var list map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(data, &list)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		problem = strings.TrimSpace(problem + " This project's .mrcode/mcp.json could not be read, so its servers are not offered: " + err.Error())
	}
	return problem
}

// keepOwnersFields compares a server as written with what Mr. Code would
// write. same means nothing changed, so the file is left as written;
// otherwise merged holds the new values with every field the owner added
// (one Mr. Code does not write) kept.
func keepOwnersFields(old, fresh json.RawMessage) (same bool, merged json.RawMessage) {
	var entry mcpConfigEntry
	if json.Unmarshal(old, &entry) == nil {
		if profile, ok := entry.profile(); ok {
			profile.Needs, profile.Here, profile.From, profile.Source = entry.Needs, entry.Here, entry.From, entry.Source
			if was, err := json.Marshal(fileEntry(profile)); err == nil && string(was) == string(fresh) {
				return true, nil
			}
		}
	}
	var written, next map[string]json.RawMessage
	if json.Unmarshal(old, &written) != nil || json.Unmarshal(fresh, &next) != nil {
		return false, nil
	}
	for _, field := range []string{"type", "url", "serverUrl", "httpUrl", "command", "args", "env", "environment", "headers", "http_headers", "env_http_headers", "bearer_token_env_var", "needs", "here", "from", "source", "transport"} {
		delete(written, field)
	}
	// A key the owner wrote stays unless the new value names that header.
	var before struct {
		Headers map[string]string `json:"headers"`
		Env     map[string]string `json:"env"`
	}
	_ = json.Unmarshal(old, &before)
	for field, was := range map[string]map[string]string{"headers": before.Headers, "env": before.Env} {
		if len(was) == 0 {
			continue
		}
		now := map[string]string{}
		if raw, ok := next[field]; ok {
			_ = json.Unmarshal(raw, &now)
		}
		for key, value := range was {
			if _, ok := now[key]; !ok {
				now[key] = value
			}
		}
		if raw, err := json.Marshal(now); err == nil {
			next[field] = raw
		}
	}
	for key, value := range next {
		written[key] = value
	}
	out, err := json.Marshal(written)
	if err != nil {
		return false, nil
	}
	return false, out
}
