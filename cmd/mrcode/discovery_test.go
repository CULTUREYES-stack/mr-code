package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMCPDiscoveryDoesNotImportOtherClientsSecrets(t *testing.T) {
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
		if !ok || !server.authRequired || server.TokenEnv != "" {
			t.Fatalf("remote %s discovery must keep authentication separate", name)
		}
	}
	if got := found["local"].Command; len(got) != 2 || got[1] != "one two" {
		t.Fatal("local server arguments were not preserved")
	}
}
