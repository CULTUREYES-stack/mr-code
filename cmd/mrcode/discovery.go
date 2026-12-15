package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type discoveredMCP struct {
	mcpProfile
	source       string
	authRequired bool
	// plugin names the installed plugin the server comes with.
	plugin string
}

func discoverMCP(root, home, configDir string) map[string]discoveredMCP {
	type entry struct {
		Type, URL      string
		Command        any
		Args           []string
		Enabled        *bool
		Headers        map[string]any
		Env            map[string]any
		Environment    map[string]any
		TokenName      string            `toml:"bearer_token_env_var"`
		EnvHTTPHeaders map[string]string `toml:"env_http_headers"`
		HTTPHeaders    map[string]string `toml:"http_headers"`
		OAuth          any
	}
	type config struct {
		MCPServers map[string]entry                                 `json:"mcpServers" toml:"mcp_servers"`
		Servers    map[string]entry                                 `json:"servers"`
		MCP        map[string]json.RawMessage                       `json:"mcp"`
		Projects   map[string]struct{ MCPServers map[string]entry } `json:"projects"`
	}
	sources := []string{
		filepath.Join(root, ".mcp.json"), filepath.Join(root, ".cursor", "mcp.json"), filepath.Join(root, ".vscode", "mcp.json"),
		filepath.Join(root, ".codex", "config.toml"), filepath.Join(root, "opencode.json"),
	}
	if home != "" {
		sources = append(sources, filepath.Join(home, ".claude.json"), filepath.Join(home, ".cursor", "mcp.json"), filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, ".copilot", "mcp-config.json"))
		sources = append(sources, filepath.Join(home, ".config", "opencode", "opencode.json"))
	}
	if configDir != "" {
		sources = append(sources, filepath.Join(configDir, "opencode", "opencode.json"))
	}
	// Installed plugins' MCP servers; ${CLAUDE_PLUGIN_ROOT} is their folder.
	pluginOf, pluginName := map[string]string{}, map[string]string{}
	if configDir != "" {
		for _, p := range loadPlugins(configDir).Installed {
			for _, file := range pluginMCPFiles(p.Path) {
				sources = append(sources, file)
				pluginOf[file], pluginName[file] = p.Path, p.Name
			}
		}
	}
	found := make(map[string]discoveredMCP)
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
				if _, exists := found[name]; exists {
					continue
				}
				var command []string
				switch v := value.Command.(type) {
				case string:
					if v != "" {
						command = append([]string{v}, value.Args...)
					}
				case []string:
					command = v
				case []any:
					for _, arg := range v {
						s, ok := arg.(string)
						if !ok {
							command = nil
							break
						}
						command = append(command, s)
					}
				}
				if len(command) == 0 && value.URL == "" {
					continue
				}
				// A local server's settings come with it; ${NAME} values are
				// filled from the environment when it starts.
				env := make(map[string]string)
				for _, settings := range []map[string]any{value.Env, value.Environment} {
					for key, v := range settings {
						if s, ok := v.(string); ok {
							env[key] = s
						}
					}
				}
				found[name] = discoveredMCP{
					mcpProfile:   mcpProfile{URL: value.URL, Command: command, Env: env, Source: source, Transport: map[bool]string{true: "sse"}[value.Type == "sse"]},
					source:       source,
					plugin:       pluginName[source],
					authRequired: len(value.Headers)+len(value.HTTPHeaders)+len(value.EnvHTTPHeaders) > 0 || value.TokenName != "",
				}
			}
		}
	}
	return found
}
