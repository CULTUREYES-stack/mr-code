package main

import (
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
}

func (m *model) mcpEntries() ([]mcpEntry, error) {
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	discovered := discoverMCP(m.root, home, configDir)
	files, err := os.ReadDir(filepath.Join(m.stateDir, "mcps"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var entries []mcpEntry
	seen := map[string]bool{}
	for _, file := range files {
		name := strings.TrimSuffix(file.Name(), ".json")
		if !mcpAlias.MatchString(name) || !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		seen[name] = true
		entry := mcpEntry{name: name, detail: "saved · not connected"}
		if server, ok := m.mcpClients[name]; ok {
			entry.connected, entry.tools = true, len(server.tools)
		}
		entries = append(entries, entry)
	}
	for name, server := range discovered {
		if seen[name] {
			continue
		}
		seen[name] = true
		entry := mcpEntry{name: name, detail: "found in " + server.source, auth: server.authRequired}
		if server.plugin != "" {
			entry.detail = "comes with the plugin " + server.plugin
		}
		if client, ok := m.mcpClients[name]; ok {
			entry.connected, entry.tools = true, len(client.tools)
		}
		entries = append(entries, entry)
	}
	for _, preset := range mcpPresets {
		if seen[preset.Name] {
			continue
		}
		entries = append(entries, mcpEntry{name: preset.Name, detail: "ready to connect · " + preset.Description})
	}
	for i := range entries {
		if entries[i].connected {
			entries[i].detail = "connected · " + tasksWordAs(entries[i].tools, "tool")
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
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
		{label: "Search the MCP Registry…", detail: "the public catalog of MCP servers: type what you need, then pick one", pick: typeCommand("/mcp search ")},
		{label: "Add a server you run yourself…", detail: `a name and its command, e.g. notes "npx","-y","notes-mcp"`, pick: typeCommand("/mcp stdio ")},
	}
	for _, e := range entries {
		entry := e
		items = append(items, menuItem{label: entry.name, detail: entry.detail, pick: func(m *model) tea.Cmd { m.mcpServerMenu(entry); return nil }})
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
			menuItem{label: "Connect", detail: "a sign-in opens in the browser when the server asks for one", pick: runChoice("/mcp connect " + name)},
			menuItem{label: "Show what it runs", detail: "the program or address, and where it was found", pick: runChoice("/mcp show " + name)},
		)
		if entry.auth {
			items = append(items, menuItem{label: "Use a token instead…", detail: "the name of an environment variable that holds it", pick: typeCommand("/mcp auth " + name + " ")})
		}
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
		short := strings.TrimPrefix(full, "mcp_"+server+"_")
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
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, n := range names {
		name, source := n, paths[n].source
		items = append(items, menuItem{label: name, detail: source, pick: func(m *model) tea.Cmd {
			m.openMenu(name, []menuItem{
				{label: "Turn it on for this session", detail: "otherwise the model loads it itself when a task calls for it", pick: runChoice("/skills use " + name)},
				{label: "Read it", detail: source, pick: runChoice("/skills show " + name)},
			})
			return nil
		}})
	}
	items = append(items, menuItem{label: "Get more skills…", detail: "install plugins from a marketplace", pick: func(m *model) tea.Cmd { m.pluginsMenu(); return nil }})
	m.openMenu("Skills", items)
}

// resumeMenu lists the project's chats, newest first: Enter opens one.
func (m *model) resumeMenu(sessions []savedSession) {
	var items []menuItem
	for _, s := range sessions {
		session := s
		label := session.preview
		if label == "" {
			label = session.id
		}
		detail := session.updated.Local().Format("Jan 2, 2006 at 15:04")
		if filepath.Base(m.sessionPath) == session.id+".json" {
			detail += " · this chat"
		}
		items = append(items, menuItem{label: label, detail: detail, pick: func(m *model) tea.Cmd {
			if m.busy || m.working {
				m.waitsForWork("resume")
				return nil
			}
			if err := m.resume(session.id); err != nil {
				m.addBlock("notice", "Resume", err.Error())
			}
			return nil
		}})
	}
	items = append(items, menuItem{label: "Remove a chat…", detail: "the project's files and plan stay", pick: func(m *model) tea.Cmd {
		var remove []menuItem
		for _, s := range sessions {
			session := s
			label := session.preview
			if label == "" {
				label = session.id
			}
			remove = append(remove, menuItem{label: label, detail: session.updated.Local().Format("Jan 2, 2006 at 15:04"), pick: func(m *model) tea.Cmd {
				m.confirmMenu("Remove the chat "+label+"? The project's files and plan stay", "Remove the chat", "Keep it", func(m *model) {
					m.handleResume("sessions", []string{"/sessions", "delete", session.id})
					m.handleResume("sessions", []string{"/sessions", "delete", session.id, "confirm"})
				})
				return nil
			}})
		}
		m.openMenu("Remove a chat", remove)
		return nil
	}})
	m.openMenu("Resume a chat", items)
}

// teamMenu lists the team's roles; picking one chooses its model.
func (m *model) teamMenu() {
	coder := m.coderModel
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
		{label: "Add advisor", detail: strings.Join(m.judgeModels, ", "), pick: choose("/advisor")},
	}
	for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
		items = append(items, menuItem{label: "Specialist " + name, detail: m.specialists[name], pick: choose("/specialist " + name)})
	}
	if m.coderModel != "" {
		items = append(items, menuItem{label: "Use Main for edits", detail: "remove the dedicated Coder", pick: then("/orchestra off")})
	}
	if len(m.judgeModels) > 0 {
		items = append(items, menuItem{label: "Clear advisors", detail: "remove advisor assignments", pick: then("/advisor off")})
	}
	if m.coderModel != "" || len(m.judgeModels) > 0 || len(m.specialists) > 0 {
		items = append(items, menuItem{label: "Work alone", detail: m.modelName + " does everything, no team", pick: choose("/team solo")})
	}
	m.openMenu("Team", items)
}
