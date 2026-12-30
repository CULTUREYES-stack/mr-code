package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// serverAsk is a step of the model's mcp_servers tool. The screen runs it
// with the same code the owner's /mcp command runs, and answers on reply.
type serverAsk struct {
	command string
	reply   chan string
}

// serverStep is what the screen hears while it runs one: the notices it
// gave, and whether a connection started, whose end answers it later.
type serverStep struct {
	reply   chan string
	said    []string
	started bool
}

func (m *model) runServerAsk(ask serverAsk) tea.Cmd {
	if filter, ok := strings.CutPrefix(ask.command, "list"); ok {
		ask.reply <- m.serverList(strings.TrimSpace(filter))
		return nil
	}
	step := &serverStep{reply: ask.reply}
	m.serverStep = step
	cmd := m.mcpCommand(ask.command)
	m.serverStep = nil
	if !step.started {
		said := strings.Join(step.said, "\n")
		if said == "" {
			said = "Nothing was done."
		}
		ask.reply <- said
	}
	return cmd
}

// serverOutcome says how a connection the model asked for ended.
func (m *model) serverOutcome(name string) string {
	if server, ok := m.mcpClients[name]; ok {
		return fmt.Sprintf("%s is connected, with %s named mcp_%s_…: they are yours from your next step.", name, tasksWordAs(len(server.tools), "tool"), name)
	}
	said := name + " did not connect"
	if why := m.mcpFailed[name]; why != "" {
		said += ": " + why
	}
	if profile, ok := m.mcpProfileOf(name, discoverMCPHere(m)); ok {
		said += ". To connect, it " + profile.toConnect()
	}
	return said + "."
}

// serverList is the owner's /mcp list as words, with the plugins installed
// and those the marketplaces offer, for the words in filter.
func (m *model) serverList(filter string) string {
	words := strings.Fields(strings.ToLower(filter))
	matches := func(line string) bool {
		line = strings.ToLower(line)
		for _, word := range words {
			if !strings.Contains(line, word) {
				return false
			}
		}
		return true
	}
	var lines []string
	entries, err := m.mcpEntries()
	if err != nil {
		lines = append(lines, err.Error())
	}
	group := ""
	for _, entry := range entries {
		if line := entry.name + " · " + entry.detail; matches(line) {
			if entry.group != group {
				group = entry.group
				lines = append(lines, "", "Servers: "+group)
			}
			lines = append(lines, "- "+line)
		}
	}
	state := loadPlugins(pluginConfigDir())
	installed := map[string]bool{}
	var have []string
	for _, p := range state.Installed {
		installed[p.Name+"@"+p.Marketplace] = true
		if matches(p.Name + "@" + p.Marketplace) {
			have = append(have, p.Name+"@"+p.Marketplace)
		}
	}
	if len(have) > 0 {
		slices.Sort(have)
		lines = append(lines, "", "Plugins installed: "+strings.Join(have, ", "))
	}
	var offered []string
	for _, market := range state.Marketplaces {
		listing, err := readMarket(market.Path, market.Name)
		if err != nil {
			continue
		}
		for _, entry := range listing.Plugins {
			if id := entry.Name + "@" + market.Name; !installed[id] && matches(id+" "+entry.Description) {
				offered = append(offered, "- "+id+": "+oneLine(entry.Description))
			}
		}
	}
	if len(offered) > 0 {
		slices.Sort(offered)
		lines = append(lines, "", "Plugins the marketplaces offer, not installed:")
		lines = append(lines, offered...)
	}
	if len(lines) == 0 {
		return "Nothing matches " + filter + "."
	}
	const most = 200
	if len(lines) > most {
		lines = append(lines[:most], fmt.Sprintf("… and %d more: use more words to narrow it.", len(lines)-most))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// serversToolOf lets the model set up servers and plugins itself, with the
// code the owner's /mcp and /plugins commands run. Each step passes approve,
// so the owner's permission level and rules decide whether a card asks.
func (m *model) serversToolOf(approve askFunc) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "mcp_servers",
			Description: "See, connect or add servers and plugins.\n- list: all of them; filter narrows it.\n- connect: one from the list, by name.\n- add: a new one, from the address, settings block or install line its page gives, another agent's line included.\n- install_plugin: name@marketplace.\n- A key a server needs is asked of the owner. None is written here.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"list", "connect", "add", "install_plugin"}},
					"name":   map[string]any{"type": "string", "description": "The server's name (connect; optional for add), or the plugin as name@marketplace (install_plugin)"},
					"from":   map[string]any{"type": "string", "description": "add: the address, settings block or install line the server's page gives"},
					"filter": map[string]any{"type": "string", "description": "list: words to narrow it"},
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var in struct{ Action, Name, From, Filter string }
			if err := json.Unmarshal(raw, &in); err != nil {
				return agent.ToolResult{}, err
			}
			in.Name, in.From = strings.TrimSpace(in.Name), strings.TrimSpace(in.From)
			refuse := func(text string) (agent.ToolResult, error) {
				return agent.ToolResult{Content: text, IsError: true}, nil
			}
			if m.headless && in.Action != "list" {
				return refuse("A run without a screen cannot set up servers: nobody is there for a sign-in or a key. The owner does it with /mcp in Mr. Code.")
			}
			var command string
			switch in.Action {
			case "list":
				command = "list " + in.Filter
			case "connect":
				if !mcpAlias.MatchString(in.Name) {
					return refuse("Give the server's name, as mcp_servers list shows it.")
				}
				discovered := discoverMCPHere(m)
				profile, ok := m.mcpProfileOf(in.Name, discovered)
				if !ok {
					return refuse("No server named " + in.Name + ". mcp_servers list shows them; a new one is added with add, from its page.")
				}
				_, own := sharedMCP()[in.Name]
				if _, err := os.Stat(filepath.Join(m.settingsDir(), "mcps", in.Name+".json")); err == nil {
					own = true
				}
				server, found := discovered[in.Name]
				if found && server.foreign && !own {
					return refuse(in.Name + " is in " + agentOf(server.source) + "'s settings. Other agents' servers are theirs until the owner brings one in: /mcp, Bring in from other agents.")
				}
				origin, verb := "In Mr. Code's list", "connect"
				if found && server.inProject && profile.Source == server.source {
					// The project's entry as it is now, not as it was saved.
					profile, own = server.mcpProfile, false
				}
				switch {
				case own:
				case found && server.plugin != "":
					origin = "Comes with the plugin " + server.plugin
				case found && server.inProject:
					// The card is the owner's yes to a program the project names.
					origin, verb = "From this project's settings: "+server.source, "trust"
				}
				detail := "Server: " + in.Name + "\n" + origin + "\nIt " + profile.toConnect() + "."
				if len(profile.Command) != 0 {
					detail += "\nIt " + profile.where()
				}
				detail += m.signsInAs(in.Name, profile)
				ok, err := approve(ctx, "MCP · "+in.Name+" · connect server", detail)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return refuse("The owner did not connect " + in.Name + ".")
				}
				command = "/mcp " + verb + " " + in.Name
			case "add":
				if in.From == "" {
					return refuse("Give what the server's page gives: its address, its settings block, or its install line.")
				}
				text := in.From
				if in.Name != "" && (strings.HasPrefix(text, "{") || !strings.ContainsAny(text, " \n") && strings.Contains(text, "://")) {
					text = in.Name + " " + text
				}
				name, profile, err := readAdd(text)
				if err != nil {
					return refuse("Not added: " + err.Error() + ".")
				}
				// A key written here would stay in the conversation: it is
				// named as ${NAME}, and the owner gives it in the hidden box.
				if writtenKey(profile) {
					return refuse("Not added: a key is written in it.\nWrite it as ${NAME}, such as \"Authorization\": \"Bearer ${SERVICE_API_KEY}\". The owner is asked for it.")
				}
				detail := "Server: " + name + "\nIt " + profile.where()
				if profile.needsTrust() && len(profile.Command) == 0 {
					detail += "\nIt " + profile.toConnect()
				}
				if len(profile.Env) != 0 {
					detail += "\nWith settings: " + visible(strings.Join(slices.Sorted(maps.Keys(profile.Env)), ", "))
				}
				detail += m.signsInAs(name, profile)
				if replaced := replaces(name, profile); replaced != "" {
					detail += "\n" + replaced
				}
				detail += "\nIt goes in Mr. Code's list (~/.mrcode/mcp.json), for every project."
				ok, err := approve(ctx, "MCP · "+name+" · add server", detail)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return refuse("The owner did not add " + name + ".")
				}
				command = "/mcp add " + text
			case "install_plugin":
				return m.installPluginStep(ctx, in.Name, approve)
			default:
				return refuse("action is list, connect, add or install_plugin.")
			}
			reply := make(chan string, 1)
			select {
			case m.streamQueue <- serverAsk{command: command, reply: reply}:
			case <-ctx.Done():
				return agent.ToolResult{}, ctx.Err()
			}
			select {
			case said := <-reply:
				return agent.ToolResult{Content: said}, nil
			case <-ctx.Done():
				return agent.ToolResult{}, ctx.Err()
			}
		},
	}
}

// installPluginStep installs a plugin the way /plugins install does.
func (m *model) installPluginStep(ctx context.Context, id string, approve askFunc) (agent.ToolResult, error) {
	name, marketName, _ := strings.Cut(id, "@")
	if name == "" {
		return agent.ToolResult{Content: "Give the plugin as name@marketplace, as mcp_servers list shows it.", IsError: true}, nil
	}
	configDir := pluginConfigDir()
	state := loadPlugins(configDir)
	type found struct {
		market marketplaceRecord
		entry  marketEntry
	}
	var all []found
	for _, market := range state.Marketplaces {
		if marketName != "" && market.Name != marketName {
			continue
		}
		listing, err := readMarket(market.Path, market.Name)
		if err != nil {
			continue
		}
		for _, entry := range listing.Plugins {
			if entry.Name == name {
				all = append(all, found{market, entry})
			}
		}
	}
	switch len(all) {
	case 0:
		return agent.ToolResult{Content: "No plugin " + id + " in the marketplaces added. mcp_servers list shows what they offer; the owner adds a marketplace with /plugins add.", IsError: true}, nil
	case 1:
	default:
		var ids []string
		for _, f := range all {
			ids = append(ids, f.entry.Name+"@"+f.market.Name)
		}
		return agent.ToolResult{Content: "More than one marketplace has " + name + ": " + strings.Join(ids, ", ") + ". Name one.", IsError: true}, nil
	}
	pick := all[0]
	ok, err := approve(ctx, "Install plugin", "Plugin: "+pick.entry.Name+"@"+pick.market.Name+"\nFrom: "+pick.market.Source)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "The owner did not install " + id + ".", IsError: true}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	plugin, err := installPlugin(ctx, configDir, pick.market, pick.entry)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{Content: "Not installed: " + err.Error(), IsError: true}, nil
	}
	used, _ := pluginParts(plugin.Path)
	text := plugin.Name + " is installed."
	if len(used) > 0 {
		text += " It brings " + strings.Join(used, " and ") + ": its skills are found with use_skill, and its servers are in mcp_servers list, to connect."
	} else {
		text += " It brings nothing Mr. Code uses."
	}
	if unused := pluginUnused(plugin.Path); unused != "" {
		text += " " + unused
	}
	if check, skills := pluginSkillCheck(plugin); skills {
		m.say(plugin.Name + "\n" + check.String())
		text += "\n" + check.String()
	}
	return agent.ToolResult{Content: text}, nil
}

// writtenKey reports a key written in full in a server's line, address or
// settings: any header
// that is not a ${NAME}, and a setting named or shaped like a key.
func writtenKey(profile mcpProfile) bool {
	if _, key := addressKey(profile.URL); key != "" {
		return true
	}
	for i, word := range profile.Command {
		before := ""
		if i > 0 {
			before = profile.Command[i-1]
		}
		if _, key := lineKey(before, word); key != "" {
			return true
		}
	}
	for key, value := range profile.Headers {
		if _, named := onlyReferences(map[string]string{key: value})[key]; !named {
			return true
		}
	}
	for key, value := range profile.Env {
		if _, named := onlyReferences(map[string]string{key: value})[key]; named {
			continue
		}
		upper := strings.ToUpper(key)
		for _, word := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "AUTH"} {
			if strings.Contains(upper, word) {
				return true
			}
		}
		if looksLikeKey(value) || secretLike.MatchString(value) {
			return true
		}
	}
	return false
}
