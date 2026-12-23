package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

type discoveredMCP struct {
	mcpProfile
	source       string
	authRequired bool
	// plugin names the installed plugin the server comes with.
	plugin string
	// also is the same name found in other configs, after this one.
	also []discoveredMCP
	// inProject is an entry of the open project's own config: it stands only
	// for itself, and never gives its settings to a server saved elsewhere.
	inProject bool
	// foreign is an entry of another agent's settings: it comes into Mr.
	// Code only when the owner picks it (/import), and is his from then on.
	foreign bool
}

// hasKeys reports whether the entry says how to send a key.
func (p mcpProfile) hasKeys() bool {
	return len(p.Headers) > 0 || p.TokenEnv != "" || len(p.Env) > 0
}

// sameServer reports whether two entries start the same server.
func sameServer(a, b mcpProfile) bool {
	return slices.Equal(a.Command, b.Command) && strings.TrimRight(a.URL, "/") == strings.TrimRight(b.URL, "/")
}

// from is the entry for this server in the given config, else the first one
// outside the open project; written there without its key, the same server
// written with one elsewhere, never in the project's own config.
func (d discoveredMCP) from(source string) (discoveredMCP, bool) {
	all := append([]discoveredMCP{d}, d.also...)
	found := -1
	for i, entry := range all {
		if entry.source == source {
			found = i
			break
		}
	}
	for i, entry := range all {
		if found < 0 && !entry.inProject {
			found = i
		}
	}
	if found < 0 {
		return discoveredMCP{}, false
	}
	picked := all[found]
	for _, entry := range all {
		if !picked.hasKeys() && entry.hasKeys() && !entry.inProject && sameServer(entry.mcpProfile, picked.mcpProfile) {
			return entry, true
		}
	}
	return picked, true
}

// discoveryCache is the last servers found, and the files they were read from.
var discoveryCache struct {
	sync.Mutex
	key   string
	found map[string]discoveredMCP
}

// discoveryKey names the files discovery reads, with their size and time,
// and the plugins installed.
func discoveryKey(root, home, configDir string, sources []string) string {
	var b strings.Builder
	b.WriteString(root + "\x00" + home + "\x00" + configDir)
	for _, path := range append(sources, filepath.Join(pluginsDir(pluginConfigDir()), "plugins.json")) {
		if info, err := os.Stat(path); err == nil {
			fmt.Fprintf(&b, "\x00%s %d %d", path, info.Size(), info.ModTime().UnixNano())
		}
	}
	return b.String()
}

func discoverMCP(root, home, configDir string) (found map[string]discoveredMCP) {
	type entry = mcpConfigEntry
	type config struct {
		MCPServers map[string]entry                                 `json:"mcpServers" toml:"mcp_servers"`
		Servers    map[string]entry                                 `json:"servers"`
		MCP        map[string]json.RawMessage                       `json:"mcp"`
		Projects   map[string]struct{ MCPServers map[string]entry } `json:"projects"`
	}
	var sources []string
	ownProject := ""
	if root != "" && root != home {
		// The project's own servers for Mr. Code, in the same shape as his.
		ownProject = filepath.Join(root, ".mrcode", "mcp.json")
		sources = append(sources, ownProject)
	}
	sources = append(sources,
		filepath.Join(root, ".mcp.json"), filepath.Join(root, ".cursor", "mcp.json"), filepath.Join(root, ".vscode", "mcp.json"),
		filepath.Join(root, ".codex", "config.toml"), filepath.Join(root, "opencode.json"),
	)
	if home != "" {
		sources = append(sources, filepath.Join(home, ".claude.json"), filepath.Join(home, ".cursor", "mcp.json"), filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, ".copilot", "mcp-config.json"))
		sources = append(sources, filepath.Join(home, ".config", "opencode", "opencode.json"))
	}
	if configDir != "" {
		sources = append(sources, filepath.Join(configDir, "opencode", "opencode.json"))
	}
	// The same files as last time give the same servers: reading every
	// plugin's files at each turn is what takes the time.
	// shortcut: a plugin's file edited by hand is read again once plugins.json
	// or Mr. Code restarts; key on each plugin file if that matters.
	key := discoveryKey(root, home, configDir, sources)
	discoveryCache.Lock()
	if discoveryCache.key == key {
		found := maps.Clone(discoveryCache.found)
		discoveryCache.Unlock()
		return found
	}
	discoveryCache.Unlock()
	defer func() {
		discoveryCache.Lock()
		discoveryCache.key, discoveryCache.found = key, maps.Clone(found)
		discoveryCache.Unlock()
	}()
	// Installed plugins' MCP servers; ${CLAUDE_PLUGIN_ROOT} is their folder.
	pluginOf, pluginName := map[string]string{}, map[string]string{}
	if configDir != "" {
		for _, p := range loadPlugins(pluginConfigDir()).Installed {
			for _, file := range pluginMCPFiles(p.Path) {
				sources = append(sources, file)
				pluginOf[file], pluginName[file] = p.Path, p.Name
			}
		}
	}
	found = make(map[string]discoveredMCP)
	for _, source := range sources {
		info, err := os.Stat(source)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
			continue
		}
		data, err := os.ReadFile(source)
		if err != nil {
			continue
		}
		var cfg config
		if dir := pluginOf[source]; dir != "" {
			quoted, _ := json.Marshal(dir)
			data = []byte(strings.ReplaceAll(string(data), "${CLAUDE_PLUGIN_ROOT}", string(quoted[1:len(quoted)-1])))
		}
		if strings.HasSuffix(source, ".toml") {
			err = toml.Unmarshal(data, &cfg)
		} else {
			err = json.Unmarshal(data, &cfg)
			// A plugin's own MCP file may be the map of servers itself.
			if pluginOf[source] != "" && len(cfg.MCPServers) == 0 && !strings.HasSuffix(source, "plugin.json") {
				var plain map[string]entry
				if json.Unmarshal(data, &plain) == nil {
					cfg.MCPServers, err = plain, nil
				}
			}
		}
		if err != nil {
			continue
		}
		var openCode map[string]entry
		_ = json.Unmarshal(cfg.MCP["servers"], &openCode)
		if openCode == nil {
			openCode = make(map[string]entry)
		}
		for name, raw := range cfg.MCP {
			var value entry
			if name != "servers" && json.Unmarshal(raw, &value) == nil {
				openCode[name] = value
			}
		}
		for _, entries := range []map[string]entry{cfg.Projects[root].MCPServers, cfg.MCPServers, cfg.Servers, openCode} {
			for name, value := range entries {
				if !mcpAlias.MatchString(name) || (value.Enabled != nil && !*value.Enabled) {
					continue
				}
				profile, ok := value.profile()
				if !ok {
					continue
				}
				profile.Source = source
				inProject := root != "" && root != home && inside(root, source)
				if inProject {
					profile.Approved = profile.print()
				}
				// A project's own config stays the project's, as before.
				foreign := source != ownProject && pluginName[source] == "" && !inProject
				if first, exists := found[name]; exists {
					later := discoveredMCP{mcpProfile: profile, source: source, plugin: pluginName[source], authRequired: profile.hasKeys(), inProject: inProject, foreign: foreign}
					// The same server written with its key in a later config is
					// the one that can connect.
					if !first.hasKeys() && later.hasKeys() && !later.inProject && !first.inProject && sameServer(first.mcpProfile, profile) {
						later.also, first.also = append(first.also, first), nil
						found[name] = later
					} else {
						first.also = append(first.also, later)
						found[name] = first
					}
					continue
				}
				found[name] = discoveredMCP{
					mcpProfile:   profile,
					source:       source,
					plugin:       pluginName[source],
					inProject:    inProject,
					foreign:      foreign,
					authRequired: len(value.Headers)+len(value.HTTPHeaders)+len(value.EnvHTTPHeaders) > 0 || value.TokenName != "",
				}
			}
		}
	}
	return found
}
