package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Skills and MCP servers open in the same list as every other choice. Each
// pick runs the typed command it stands for, so the two never differ.

// typeCommand puts a command that needs words from the owner into the input.
func typeCommand(command string) func(m *model) tea.Cmd {
	return func(m *model) tea.Cmd {
		m.input.SetValue(command)
		m.input.CursorEnd()
		return nil
	}
}

// runChoice runs the typed command a list choice stands for.
func runChoice(command string) func(m *model) tea.Cmd {
	return func(m *model) tea.Cmd {
		_, cmd := m.runCommand(command)
		return cmd
	}
}

// mcpEntry is one MCP server Mr. Code knows: saved, found in another tool's
// config, or a known preset.
type mcpEntry struct {
	name, detail    string
	connected, auth bool
	tools           int
	// group is where it comes from; saved means it is in Mr. Code's list;
	// here means it starts only where it was connected, not everywhere.
	group       string
	saved, here bool
	// bringIn is the row that opens other agents' servers to pick from;
	// problem, the one that says mcp.json cannot be read.
	bringIn, problem bool
	// needs says what connecting it takes, for one not connected.
	needs string
}

// The headings of the server list; plugin servers sort after the known ones.
const (
	groupConnected = "Connected"
	groupSaved     = "Saved · one pick connects it"
	groupProject   = "In this project's own settings"
	groupComputer  = "Other agents on this computer"
	groupPlugins   = "From your plugins · "
	groupPreset    = "Known servers, ready to connect"
)

func (m *model) mcpEntries() ([]mcpEntry, error) { return m.mcpEntriesOf(true) }

// mcpEntriesOf is the list; with needs false it skips what connecting each
// one takes, for the model's note, which only names them.
func (m *model) mcpEntriesOf(needs bool) ([]mcpEntry, error) {
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	discovered := discoverMCP(m.root, home, configDir)
	files, err := os.ReadDir(filepath.Join(m.settingsDir(), "mcps"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var entries []mcpEntry
	seen := map[string]bool{}
	add := func(entry mcpEntry) {
		seen[entry.name] = true
		if server, ok := m.mcpClients[entry.name]; ok {
			entry.connected, entry.tools, entry.group = true, len(server.tools), groupConnected
			entry.detail = "connected · " + tasksWordAs(entry.tools, "tool")
			if server.account != "" && server.account != mainAccount {
				entry.detail += " · account " + server.account
			}
		}
		if entry.here {
			entry.detail += " · only where you connected it"
		}
		if !entry.connected && needs {
			if profile, ok := m.mcpProfileOf(entry.name, discovered); ok {
				entry.needs = profile.toConnect()
				entry.detail += " · " + entry.needs
			}
		}
		entries = append(entries, entry)
	}
	shared := sharedMCP()
	for _, file := range files {
		name := strings.TrimSuffix(file.Name(), ".json")
		if !mcpAlias.MatchString(name) || !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		add(mcpEntry{name: name, detail: m.notConnected(name), group: groupSaved, saved: true, here: shared[name].Here})
	}
	for name, profile := range shared {
		if !seen[name] {
			add(mcpEntry{name: name, detail: m.notConnected(name), group: groupSaved, saved: true, here: profile.Here})
		}
	}
	var categories map[string]string
	elsewhere := 0
	for name, server := range discovered {
		if seen[name] {
			continue
		}
		// Other agents' servers are theirs until the owner brings one in.
		if server.foreign {
			elsewhere++
			continue
		}
		entry := mcpEntry{name: name, detail: "found in " + server.source, group: groupComputer, auth: server.authRequired}
		if inside(m.root, server.source) && !m.launch {
			entry.group = groupProject
		}
		if server.plugin != "" {
			if categories == nil {
				categories = map[string]string{}
				state := loadPlugins(pluginConfigDir())
				groups := pluginGroups(state)
				for _, p := range state.Installed {
					categories[p.Name] = groups[p.Name+"@"+p.Marketplace]
				}
			}
			group := categories[server.plugin]
			if group == "" {
				group = otherGroup
			}
			entry.detail, entry.group = "comes with the plugin "+server.plugin, groupPlugins+group
		}
		add(entry)
	}
	for _, preset := range mcpPresets {
		if !seen[preset.Name] {
			add(mcpEntry{name: preset.Name, detail: preset.Description, group: groupPreset})
		}
	}
	if problem := m.serversProblem(); problem != "" {
		entries = append([]mcpEntry{{name: "mcp.json needs fixing", detail: problem, group: groupConnected, problem: true}}, entries...)
	}
	if elsewhere > 0 {
		entries = append(entries, mcpEntry{name: "Bring in from other agents", detail: tasksWordAs(elsewhere, "server") + " in Claude Code, Codex, Cursor and others' settings · pick the ones Mr. Code should have", group: groupComputer, bringIn: true})
	}
	rank := func(group string) int {
		if strings.HasPrefix(group, groupPlugins) {
			return 5
		}
		return slices.Index([]string{groupConnected, groupSaved, groupProject, groupComputer, groupPreset}, group)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if rank(a.group) != rank(b.group) {
			return rank(a.group) < rank(b.group)
		}
		if a.group != b.group {
			return !strings.HasSuffix(a.group, otherGroup) && (strings.HasSuffix(b.group, otherGroup) || a.group < b.group)
		}
		return a.name < b.name
	})
	return entries, nil
}

// tasksWordAs counts in plain English: "1 tool", "3 tools".
func tasksWordAs(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func (m *model) mcpMenu() {
	entries, err := m.mcpEntries()
	if err != nil {
		m.addBlock("notice", "MCP servers", err.Error())
		return
	}
	items := []menuItem{
		{label: "Add a server from its page…", detail: "paste its address, its settings block or the line it gives for another agent", pick: typeCommand("/mcp add ")},
		{label: "Search the MCP Registry…", detail: "the public catalog of MCP servers: type what you need, then pick one", pick: typeCommand("/mcp search ")},
		{label: "Add a server you run yourself…", detail: `a name and its command, e.g. notes "npx","-y","notes-mcp"`, pick: typeCommand("/mcp stdio ")},
	}
	for _, e := range entries {
		entry := e
		state := "available"
		if entry.connected {
			state = "connected"
		} else if entry.saved {
			state = "installed"
		}
		pick := func(m *model) tea.Cmd { m.mcpServerMenu(entry); return nil }
		if entry.bringIn {
			pick = func(m *model) tea.Cmd { m.importServersMenu(); return nil }
		}
		if entry.problem {
			pick = func(m *model) tea.Cmd {
				m.mcpNotice("MCP servers", entry.detail+"\nFix the file, or remove it to start a new list; /mcp again reads it.")
				return nil
			}
		}
		items = append(items, menuItem{label: entry.name, detail: entry.detail, group: entry.group, state: state, pick: pick})
	}
	m.openMenu("MCP servers", items)
}

func (m *model) mcpServerMenu(entry mcpEntry) {
	name := entry.name
	var items []menuItem
	if entry.connected {
		items = append(items,
			menuItem{label: "Its tools", detail: tasksWordAs(entry.tools, "tool") + " · turn each on or off", pick: func(m *model) tea.Cmd { m.mcpToolsMenu(name); return nil }},
			menuItem{label: "Resources it offers", detail: "files and data the server shares", pick: runChoice("/mcp resources " + name)},
			menuItem{label: "Prompts it offers", detail: "ready-made requests the server provides", pick: runChoice("/mcp prompts " + name)},
			menuItem{label: "Disconnect", detail: "its tools leave the conversation", pick: runChoice("/mcp disconnect " + name)},
		)
	} else {
		items = append(items,
			menuItem{label: "Connect", detail: cmp.Or(entry.needs, "a sign-in opens in the browser when the server asks for one"), pick: runChoice("/mcp connect " + name)},
			menuItem{label: "Show what it runs", detail: "the program or address, and where it was found", pick: runChoice("/mcp show " + name)},
		)
		if entry.auth {
			items = append(items, menuItem{label: "Use a token instead…", detail: "the name of an environment variable that holds it", pick: typeCommand("/mcp auth " + name + " ")})
		}
	}
	if _, account, signs := m.mcpSignsIn(name); signs {
		items = append(items, menuItem{label: "Account: " + account, detail: "use another one in this project, or sign out", pick: runChoice("/mcp account " + name)})
	}
	if entry.saved || entry.connected {
		choice := menuItem{label: "Start it only where I connect it", detail: "now it starts in every project", pick: runChoice("/mcp here " + name)}
		if entry.here {
			choice = menuItem{label: "Start it in every project", detail: "it is ready wherever you work; now only where you connected it", pick: runChoice("/mcp everywhere " + name)}
		}
		items = append(items, choice)
	}
	if entry.saved {
		items = append(items, menuItem{label: "Remove from my list", detail: "with its kept key; /mcp add brings it back", pick: runChoice("/mcp remove " + name)})
	}
	m.openMenu(name, items)
}

func (m *model) mcpToolsMenu(server string) {
	client, ok := m.mcpClients[server]
	if !ok {
		m.addBlock("notice", "MCP servers", server+" is not connected.")
		return
	}
	var items []menuItem
	for _, tool := range client.tools {
		full := tool.Spec().Name
		short := strings.TrimPrefix(cmp.Or(m.mcpLabels[full], full), server+" · ")
		on := !m.mcpDisabled[full]
		detail, command := "on · pick to turn off", "/mcp disable "+server+" "+short
		if !on {
			detail, command = "off · pick to turn on", "/mcp enable "+server+" "+short
		}
		items = append(items, menuItem{label: short, detail: detail, pick: func(m *model) tea.Cmd {
			m.runCommand(command)
			m.mcpToolsMenu(server)
			return nil
		}})
	}
	m.openMenu(server+" tools", items)
}

func (m *model) skillsMenu() {
	paths, done, err := m.findSkills()
	defer done()
	if err != nil {
		m.addBlock("notice", "Skills", err.Error())
		return
	}
	var items []menuItem
	if n := len(m.activeSkills); n > 0 {
		items = append(items, menuItem{label: "Turn off the skills you turned on", detail: tasksWordAs(n, "skill") + " on for this session", pick: runChoice("/skills off")})
	}
	if fault := pluginsFault(pluginConfigDir()); fault != "" {
		m.addBlock("notice", "Plugins", fault)
	}
	state := loadPlugins(pluginConfigDir())
	groups := pluginGroups(state)
	var all []menuItem
	for n, location := range paths {
		name, source, label := n, location.source, location.source
		if location.plugin != "" {
			label = "plugin " + pluginLabel(source)
		}
		mark := "installed"
		if slices.Contains(m.activeSkills, name) {
			mark, label = "connected", "on for this session · "+label
		}
		all = append(all, menuItem{label: name, detail: label, group: skillGroup(name, location, groups), state: mark, pick: func(m *model) tea.Cmd {
			check := location.check()
			m.openMenu(name, []menuItem{
				{label: "Turn it on for this session", detail: "otherwise the model loads it itself when a task calls for it", pick: runChoice("/skills use " + name)},
				{label: "Skill check: " + check.rating(), detail: "what its files hold", pick: func(m *model) tea.Cmd {
					m.addBlock("notice", name, check.String())
					return nil
				}},
				{label: "Read it", detail: strings.TrimPrefix(clipRunes(skillAbout(location), 160)+" · "+source, " · "), pick: runChoice("/skills show " + name)},
			})
			return nil
		}})
	}
	sortGroups(all)
	near := []string{ownSource, inThisProject, addedByOwner}
	slices.SortStableFunc(all, func(a, b menuItem) int {
		place := func(group string) int {
			if i := slices.Index(near, group); i >= 0 {
				return i
			}
			return len(near)
		}
		return place(a.group) - place(b.group)
	})
	if n := len(m.otherAgentsSkills()); n > 0 {
		items = append(items, menuItem{label: "Copy in from other agents…", detail: tasksWordAs(n, "skill") + " read where Claude Code, Codex and others keep them · a copy stays when they go", pick: func(m *model) tea.Cmd { m.importSkillsMenu(); return nil }})
	}
	items = append(items, menuItem{label: "Get more skills…", detail: "install plugins from a marketplace", pick: func(m *model) tea.Cmd { m.pluginsMenu(); return nil }})
	m.byGroup("Skills", items, all, "skill")
}

const (
	inThisProject = "In this project"
	addedByOwner  = "Yours"
)

// skillSubjects head the skills list, in the words marketplaces use for their
// plugins, with the words that place a skill no marketplace placed.
var skillSubjects = []struct{ name, words string }{
	{"Design", "design ux ui brand logo typography figma"},
	{"Security", "security vulnerability threat secret compliance"},
	{"Testing", "test testing playwright qa"},
	{"Database", "database sql postgres mysql redis schema"},
	{"Deployment", "deploy deployment hosting docker kubernetes cloud infrastructure aws"},
	{"Monitoring", "monitoring observability logs alerts metrics"},
	{"AI models", "llm gpu inference nvidia cuda fine-tuning embedding speech voice"},
	{"Marketing", "marketing seo campaign ads newsletter"},
	{"Documents and media", "pdf docx pptx xlsx spreadsheet slides video image audio document"},
	{"Productivity", "email calendar notes meeting tasks"},
	{"Development", "code api backend frontend react python javascript typescript sdk cli git"},
}

// skillGroup is the heading a skill stands under: whose it is when it is near
// to hand, else its subject. Its row says where it comes from.
func skillGroup(name string, location skillLocation, plugins map[string]string) string {
	switch {
	case location.source == ownSource:
		return ownSource
	case location.source == "device":
		return addedByOwner
	case strings.HasPrefix(location.source, "project"):
		return inThisProject
	}
	if group := plugins[strings.TrimPrefix(location.source, "plugin ")]; group != "" && group != otherGroup {
		return group
	}
	// Its name says it, or two of its words do: one alone is chance.
	best, most := otherGroup, 1
	names, about := plainWords(name), plainWords(skillAbout(location))
	for _, subject := range skillSubjects {
		n := 0
		for _, word := range plainWords(subject.words) {
			same := func(token string) bool { return token == word || token == word+"s" }
			if slices.ContainsFunc(names, same) {
				n += 3
			}
			if slices.ContainsFunc(about, same) {
				n++
			}
		}
		if n > most {
			best, most = subject.name, n
		}
	}
	return best
}

// teamMenu lists the team's roles; picking one chooses its model.
func (m *model) teamMenu() {
	coder := m.memberLabel(m.coderModel)
	if coder == "" {
		coder = "Main handles edits"
	}
	choose := func(command string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd { return m.pickModelFor(command) }
	}
	then := func(command string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd {
			_, cmd := m.runCommand(command)
			_, reopen := m.runCommand("/team")
			return tea.Batch(cmd, reopen)
		}
	}
	items := []menuItem{
		{label: "Main", detail: m.modelName, pick: choose("/model")},
		{label: "Coder", detail: coder, pick: choose("/orchestra")},
	}
	for _, id := range m.judgeModels {
		advisor := id
		detail := m.memberLabel(advisor)
		if spent := m.spend.byModel(advisor); spent > 0 {
			detail += " · " + money(spent) + " in this chat"
		}
		items = append(items, menuItem{label: "Advisor", detail: detail, pick: func(m *model) tea.Cmd {
			m.openMenu("Advisor "+advisor, []menuItem{
				{label: "Swap it for another model", pick: choose("/advisor swap " + advisor)},
				{label: "Remove it", detail: "the others stay", pick: then("/advisor remove " + advisor)},
			}).back = func(m *model) { m.teamMenu() }
			return nil
		}})
	}
	items = append(items, menuItem{label: "What each has shown", detail: "what its provider says, what was seen at work, what is not known", pick: func(m *model) tea.Cmd {
		m.addBlock("notice", "The team", m.teamRecord())
		return nil
	}})
	items = append(items, menuItem{label: "Add an advisor", detail: "reads the whole at the start and at the end, changes nothing", pick: choose("/advisor")})
	for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
		items = append(items, menuItem{label: "Specialist " + name, detail: m.memberLabel(m.specialists[name]), pick: choose("/specialist " + name)})
	}
	backups := "none: a model that runs out is waited for"
	if len(m.backupList) > 0 {
		backups = "off: a model that runs out is waited for"
		for _, entry := range m.backupList {
			if first := entry.members(); len(first) > 0 {
				backups = fmt.Sprintf("%d on, first %s", backupsOn(m.backupList), shortModel(first[0].Model))
				break
			}
		}
	}
	items = append(items, menuItem{label: "Backup models", detail: backups, pick: func(m *model) tea.Cmd { _, cmd := m.runCommand("/backup"); return cmd }})
	if m.coderModel != "" {
		items = append(items, menuItem{label: "Use Main for edits", detail: "remove the dedicated Coder", pick: then("/orchestra off")})
	}
	if len(m.judgeModels) > 0 {
		items = append(items, menuItem{label: "Clear advisors", detail: "remove advisor assignments", pick: then("/advisor off")})
	}
	if m.coderModel != "" || len(m.judgeModels) > 0 || len(m.specialists) > 0 {
		items = append(items, menuItem{label: "Work alone", detail: m.modelName + " does everything, no team", pick: then("/team solo")})
	}
	m.openMenu("Team", items)
}

// notConnected says why a server in the owner's list is not connected now.
func (m *model) notConnected(name string) string {
	if why := m.mcpFailed[name]; why != "" {
		first, _, _ := strings.Cut(why, "\n")
		return "did not connect · " + first
	}
	if m.mcpPending > 0 {
		return "in your list · starting or not connected"
	}
	return "in your list · not connected · Enter connects it"
}
