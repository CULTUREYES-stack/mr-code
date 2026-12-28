package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnotherAgentsServersAreFoundAndTheirKeysNotWritten(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	files := map[string]string{
		filepath.Join(root, ".mcp.json"):             `{"mcpServers":{"private_docs":{"url":"https://docs.example/mcp","headers":{"Authorization":"Bearer other-client-secret"}},"local":{"command":"local-server","args":["one two"]}}}`,
		filepath.Join(home, ".codex", "config.toml"): "[mcp_servers.catalog]\nurl = \"https://catalog.example/mcp\"\nbearer_token_env_var = \"CATALOG_TOKEN\"\n",
	}
	for file, data := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	found := discoverMCP(root, home, "")
	for _, name := range []string{"private_docs", "catalog"} {
		server, ok := found[name]
		if !ok || !server.authRequired {
			t.Fatalf("remote %s was not found as needing a key", name)
		}
		// What the other agent sends goes with the server when connected, and
		// is never written to Mr. Code's files.
		saved, _ := json.Marshal(server.mcpProfile)
		if strings.Contains(string(saved), "other-client-secret") {
			t.Fatalf("a key was written: %s", saved)
		}
	}
	if found["private_docs"].Headers["Authorization"] != "Bearer other-client-secret" || found["catalog"].TokenEnv != "CATALOG_TOKEN" {
		t.Fatal("the key another agent sends was not carried to the connection")
	}
	if got := found["local"].Command; len(got) != 2 || got[1] != "one two" {
		t.Fatal("local server arguments were not preserved")
	}
}
