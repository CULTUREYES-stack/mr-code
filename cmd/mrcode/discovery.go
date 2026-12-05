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
	unsupported  bool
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
		if strings.HasSuffix(source, ".toml") {
			err = toml.Unmarshal(data, &cfg)
		} else {
			err = json.Unmarshal(data, &cfg)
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
				oauth, _ := value.OAuth.(bool)
				found[name] = discoveredMCP{
					mcpProfile:   mcpProfile{URL: value.URL, Command: command},
					source:       source,
					authRequired: len(value.Headers)+len(value.HTTPHeaders)+len(value.EnvHTTPHeaders) > 0 || value.TokenName != "",
					unsupported: value.Type == "sse" || oauth || (value.OAuth != nil && value.OAuth != false) ||
						len(value.Env)+len(value.Environment) > 0 || strings.Contains(value.URL, "${") || strings.Contains(strings.Join(command, "\n"), "${"),
				}
			}
		}
	}
	return found
}
