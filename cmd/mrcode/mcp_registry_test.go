package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

// The live MCP Registry answers and its entries turn into connectable
// profiles. Runs only when MRCODE_LIVE is set, since it uses the network.
func TestRegistryLive(t *testing.T) {
	if os.Getenv("MRCODE_LIVE") == "" {
		t.Skip("set MRCODE_LIVE=1 to search the real MCP Registry")
	}
	for _, query := range []string{"github", "filesystem", "notion"} {
		servers, err := searchRegistry(context.Background(), query)
		if err != nil || len(servers) == 0 {
			t.Fatalf("%s: %d results, %v", query, len(servers), err)
		}
		for _, s := range servers[:min(3, len(servers))] {
			p, note, _ := s.profile()
			if !mcpAlias.MatchString(s.alias()) || (p.URL == "" && len(p.Command) == 0) {
				t.Errorf("%s did not become a usable profile: %+v", s.Name, p)
			}
			t.Logf("%s → %s · %s", s.Name, s.alias(), note)
		}
	}
}

// Registry entries become the commands people expect: remote first, then
// npx, uvx or docker, with the environment settings each needs.
func TestRegistryEntryBecomesAProfile(t *testing.T) {
	var s registryServer
	s.Name, s.Title = "io.github.example/weather-mcp-server", ""
	s.Packages = make([]struct {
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
	}, 1)
	s.Packages[0].RegistryType, s.Packages[0].Identifier, s.Packages[0].Version, s.Packages[0].Transport.Type = "npm", "weather-mcp", "1.2.0", "stdio"
	s.Packages[0].EnvironmentVariables = append(s.Packages[0].EnvironmentVariables, struct {
		Name       string `json:"name"`
		IsRequired bool   `json:"isRequired"`
	}{"WEATHER_KEY", true})
	p, note, err := s.profile()
	if err != nil || strings.Join(p.Command, " ") != "npx -y weather-mcp@1.2.0" || len(p.Needs) != 1 || p.Needs[0] != "WEATHER_KEY" || !strings.Contains(note, "WEATHER_KEY") {
		t.Fatalf("npm entry: %+v %q %v", p, note, err)
	}
	if s.alias() != "weather" {
		t.Fatalf("alias: %q", s.alias())
	}
}
