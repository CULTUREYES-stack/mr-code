package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The official MCP Registry is the public catalog of MCP servers, the one
// the community lists draw from. People search it and connect a server with
// their own sign-in or token.
var registryURL = "https://registry.modelcontextprotocol.io/v0/servers"

type registryServer struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Remotes     []struct {
		Type    string `json:"type"`
		URL     string `json:"url"`
		Headers []struct {
			Name       string `json:"name"`
			Value      string `json:"value"`
			IsSecret   bool   `json:"isSecret"`
			IsRequired bool   `json:"isRequired"`
		} `json:"headers"`
	} `json:"remotes"`
	Packages []struct {
		RegistryType string `json:"registryType"`
		Identifier   string `json:"identifier"`
		Version      string `json:"version"`
		Transport    struct {
			Type string `json:"type"`
		} `json:"transport"`
		EnvironmentVariables []struct {
			Name       string `json:"name"`
			IsRequired bool   `json:"isRequired"`
		} `json:"environmentVariables"`
		PackageArguments []struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"packageArguments"`
	} `json:"packages"`
}

type registryMsg struct {
	query   string
	servers []registryServer
	add     string
	err     error
}

func searchRegistry(ctx context.Context, query string) ([]registryServer, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, registryURL+"?version=latest&limit=40&search="+url.QueryEscape(query), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the MCP Registry could not be reached: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("the MCP Registry answered " + resp.Status)
	}
	var page struct {
		Servers []struct {
			Server registryServer `json:"server"`
		} `json:"servers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, err
	}
	var out []registryServer
	for _, entry := range page.Servers {
		if _, _, err := entry.Server.profile(); err == nil {
			out = append(out, entry.Server)
		}
	}
	return out, nil
}

var aliasChar = regexp.MustCompile(`[^a-z0-9_-]+`)

// headerBlank is the part of a header the owner fills in.
var headerBlank = regexp.MustCompile(`\{[^{}]*\}`)

// alias is the short name the server gets here, from its title or the last
// part of its registry name.
func (s registryServer) alias() string {
	name := s.Title
	if name == "" {
		name = s.Name[strings.LastIndexAny(s.Name, "/.")+1:]
	}
	name = strings.Trim(aliasChar.ReplaceAllString(strings.ToLower(name), "-"), "-_")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "-mcp-server"), "-mcp")
	if len(name) > 40 {
		name = strings.Trim(name[:40], "-_")
	}
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		name = "mcp-" + name
	}
	return name
}

// profile turns a registry entry into how Mr. Code connects it: a remote
// address first (nothing to install), else a package run by its usual tool.
func (s registryServer) profile() (mcpProfile, string, error) {
	for _, remote := range s.Remotes {
		switch remote.Type {
		case "streamable-http", "sse":
			if strings.Contains(remote.URL, "{") {
				continue
			}
			p := mcpProfile{URL: remote.URL}
			if remote.Type == "sse" {
				p.Transport = "sse"
			}
			note := "connects to " + p.where()
			signsIn := false
			for _, header := range remote.Headers {
				value := header.Value
				switch {
				case value != "" && !strings.Contains(value, "{"):
				case !header.IsRequired || value == "" && strings.EqualFold(header.Name, "Authorization"):
					signsIn = signsIn || header.IsSecret
					continue
				default:
					key := keyName(header.Name)
					if value = headerBlank.ReplaceAllLiteralString(value, "${"+key+"}"); value == "" {
						value = "${" + key + "}"
					}
					note += "; needs " + key + ", asked for once"
				}
				if p.Headers == nil {
					p.Headers = map[string]string{}
				}
				p.Headers[header.Name] = value
			}
			if signsIn {
				note += "; signs in through the browser, or /mcps auth " + s.alias() + " <TOKEN_ENV> with a token"
			}
			return p, note, nil
		}
	}
	for _, pkg := range s.Packages {
		if pkg.Transport.Type != "stdio" {
			continue
		}
		var p mcpProfile
		for _, env := range pkg.EnvironmentVariables {
			need := env.Name
			if !env.IsRequired {
				need += "?"
			}
			p.Needs = append(p.Needs, need)
		}
		version := pkg.Version
		switch pkg.RegistryType {
		case "npm":
			id := pkg.Identifier
			if version != "" {
				id += "@" + version
			}
			p.Command = []string{"npx", "-y", id}
		case "pypi":
			id := pkg.Identifier
			if version != "" {
				id += "==" + version
			}
			p.Command = []string{"uvx", id}
		case "oci":
			p.Command = []string{"docker", "run", "-i", "--rm"}
			for _, need := range p.Needs {
				p.Command = append(p.Command, "-e", strings.TrimSuffix(need, "?"))
			}
			p.Command = append(p.Command, pkg.Identifier)
		default:
			continue
		}
		for _, arg := range pkg.PackageArguments {
			if arg.Type == "positional" && arg.Value != "" && !strings.Contains(arg.Value, "{") {
				p.Command = append(p.Command, arg.Value)
			}
		}
		note := p.where()
		if len(p.Needs) > 0 {
			note += "; needs " + strings.Join(p.Needs, ", ") + " (? = optional): from your environment, or asked for once"
		}
		return p, note, nil
	}
	return mcpProfile{}, "", errors.New("no way to connect it from here")
}

// registryResult shows search results in the MCP panel, or connects the
// server the owner chose.
func (m *model) registryResult(msg registryMsg) tea.Cmd {
	if msg.err != nil {
		m.mcpNotice("MCP Registry", msg.err.Error())
		return nil
	}
	if msg.add != "" {
		for _, server := range msg.servers {
			if server.Name != msg.add {
				continue
			}
			profile, note, _ := server.profile()
			name := server.alias()
			if _, ok := m.mcpClients[name]; ok {
				m.mcpNotice("MCP servers", name+" is already connected.")
				return nil
			}
			m.mcpPending++
			profile.browser = true
			m.mcpNotice("MCP servers", "Connecting "+name+" from the MCP Registry: "+note+"…")
			return func() tea.Msg { return m.connectMCP(name, profile) }
		}
		msg.query = msg.add // a short name: the ones found are shown to pick from
	}
	if len(msg.servers) == 0 {
		m.mcpNotice("MCP Registry", "Nothing found for "+msg.query+".")
		return nil
	}
	var items []menuItem
	for _, server := range msg.servers {
		_, note, _ := server.profile()
		items = append(items, menuItem{label: server.alias(), detail: server.Description + " · " + note, pick: runChoice("/mcp add " + server.Name)})
	}
	m.openMenu("MCP Registry · "+msg.query, items)
	return nil
}
