package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
			p, note, err := s.profile()
			if err != nil || !mcpAlias.MatchString(s.alias()) || (p.URL == "" && len(p.Command) == 0) {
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

// A header a remote server requires is asked for once; a plain sign-in stays
// one, and a short name shows what was found.
func TestARemotesHeadersAreAskedFor(t *testing.T) {
	var s registryServer
	entry := `{"name":"io.github.x/notes","remotes":[{"type":"streamable-http","url":"https://n.example/mcp","headers":[
		{"name":"X-Api-Key","isRequired":true,"isSecret":true},{"name":"X-Auth","value":"Token {t}","isRequired":true},{"name":"X-Client","value":"agent"},{"name":"X-Extra","isSecret":true}]}]}`
	if err := json.Unmarshal([]byte(entry), &s); err != nil {
		t.Fatal(err)
	}
	p, _, err := s.profile()
	if err != nil || len(p.Headers) != 3 || p.Headers["X-Api-Key"] != "${X_API_KEY}" || p.Headers["X-Auth"] != "Token ${X_AUTH}" || p.Headers["X-Client"] != "agent" {
		t.Fatalf("%v %v", p.Headers, err)
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("search") != "my notes" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = io.WriteString(w, `{"servers":[{"server":`+entry+`},{"server":{"name":"io.github.x/empty"}}]}`)
	}))
	defer site.Close()
	defer func(real string) { registryURL = real }(registryURL)
	registryURL = site.URL
	if got, err := searchRegistry(t.Context(), "my notes"); err != nil || len(got) != 1 || got[0].Name != "io.github.x/notes" {
		t.Fatalf("the Registry's answer read as %+v, %v", got, err)
	}
	if _, err := searchRegistry(t.Context(), "x"); err == nil {
		t.Fatal("a refusal of the Registry was not said")
	}
	m := testModel()
	m.registryResult(registryMsg{query: "notes", add: "notes", servers: []registryServer{s}})
	if m.menu == nil {
		t.Fatal("the servers found for a short name are not shown")
	}
}
