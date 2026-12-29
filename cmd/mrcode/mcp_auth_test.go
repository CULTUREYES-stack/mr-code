package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// signInService is a server that asks for a sign-in the way real ones do.
// Every sign-in is a new person; its token names them.
type signInService struct {
	mu      sync.Mutex
	people  int
	refuses bool // it no longer knows this program's registration
	used    []string
	*httptest.Server
}

func newSignInService(t *testing.T) *signInService {
	s := &signInService{}
	server := mcp.NewServer(&mcp.Implementation{Name: "docs", Version: "1"}, nil)
	inner := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	answer := func(w http.ResponseWriter, code int, body map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
			answer(w, 200, map[string]any{"resource": s.URL + "/mcp", "authorization_servers": []string{s.URL}})
		case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-authorization-server"):
			answer(w, 200, map[string]any{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token", "registration_endpoint": s.URL + "/register",
				"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}})
		case r.URL.Path == "/register":
			var asked map[string]any
			_ = json.NewDecoder(r.Body).Decode(&asked)
			asked["client_id"] = "mrcode"
			answer(w, 201, asked)
		case r.URL.Path == "/token":
			_ = r.ParseForm()
			s.mu.Lock()
			refuses := s.refuses && r.Form.Get("grant_type") == "refresh_token"
			s.mu.Unlock()
			if refuses {
				answer(w, 401, map[string]any{"error": "invalid_client"})
				return
			}
			answer(w, 200, map[string]any{"access_token": "token-" + r.Form.Get("code"), "refresh_token": "again", "token_type": "Bearer", "expires_in": 3600})
		case r.URL.Path == "/mcp":
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer token-person")
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.URL+`/.well-known/oauth-protected-resource"`)
				w.WriteHeader(401)
				return
			}
			s.mu.Lock()
			s.used = append(s.used, token)
			s.mu.Unlock()
			inner.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// Each project uses its own account at the same service; switching, signing
// out and a sign-in the service refuses each touch only what they name.
func TestAServiceHasAnAccountPerProject(t *testing.T) {
	service := newSignInService(t)
	first := serverModel(t)
	inner := secretStore
	secretStore = func(dir, label string, value []byte) ([]byte, error) {
		got, err := inner(dir, label, value)
		if err == nil && value != nil {
			err = writeState(filepath.Join(dir, "remembered-provider"), []byte("test"), false)
		}
		return got, err
	}
	pages := []string{}
	t.Cleanup(func() { openPage = openBrowser })
	openPage = func(page string) {
		pages = append(pages, page)
		asked, _ := url.Parse(page)
		service.mu.Lock()
		service.people++
		code := fmt.Sprintf("person%d", service.people)
		service.mu.Unlock()
		q := asked.Query()
		if resp, err := http.Get(q.Get("redirect_uri") + "?code=" + code + "&state=" + url.QueryEscape(q.Get("state"))); err == nil {
			resp.Body.Close()
		}
	}
	address := service.URL + "/mcp"
	second := *first
	second.root, second.stateDir = t.TempDir(), t.TempDir()
	profile := mcpProfile{URL: address, browser: true}
	connect := func(m *model, want string, opened int) {
		t.Helper()
		before := len(pages)
		service.mu.Lock()
		service.used = nil
		service.mu.Unlock()
		got := m.connectMCP("docs", profile)
		if got.err != nil {
			t.Fatal(got.err)
		}
		_ = got.connection.session.Close()
		service.mu.Lock()
		defer service.mu.Unlock()
		if len(service.used) == 0 || service.used[0] != want || len(pages)-before != opened {
			t.Fatalf("signed in as %v, wanted %s; %d pages opened, wanted %d", service.used, want, len(pages)-before, opened)
		}
	}
	if err := saveSharedMCP("docs", mcpProfile{URL: address}); err != nil {
		t.Fatal(err)
	}
	connect(first, "1", 1)
	connect(first, "1", 0) // kept
	connect(&second, "1", 0)

	// The second project goes over to another account; the first keeps its own.
	second.mcpUseAccount("docs", "work")
	if second.mcpAccount("docs") != "work" || first.mcpAccount("docs") != mainAccount {
		t.Fatal("the account is not the project's own")
	}
	connect(&second, "2", 1)
	if !strings.Contains(pages[1], "prompt=select_account") || strings.Contains(pages[0], "prompt=") {
		t.Fatalf("the page does not ask which account: %v", pages)
	}
	connect(first, "1", 0)
	connect(&second, "2", 0)
	second.mcpAccountMenu("docs")
	if second.menu == nil || len(second.menu.items) != 4 || !strings.Contains(second.menu.items[1].detail, "used in this project") {
		t.Fatalf("the accounts are not listed: %+v", second.menu)
	}

	// Signed out of work: only that one is forgotten, and an open connection
	// does not bring it back.
	raw, _ := secretStore(mcpAccountDir(address, "work"), "", nil)
	var login mcpLogin
	if err := json.Unmarshal(raw, &login); err != nil {
		t.Fatal(err)
	}
	second.mcpSignOut("docs")
	login.Token.Expiry = time.Now().Add(-time.Hour)
	if _, err := loginSource(login, mcpAccountDir(address, "work")).Token(); err != nil {
		t.Fatal(err)
	}
	if signedIn(address, "work") || !signedIn(address, mainAccount) {
		t.Fatal("signing out took the wrong one, or it came back")
	}
	connect(&second, "3", 1)

	// The service no longer takes a kept sign-in: the owner is asked again.
	raw, _ = secretStore(mcpLoginDir(address), "", nil)
	_ = json.Unmarshal(raw, &login)
	login.Token.Expiry = time.Now().Add(-time.Hour)
	raw, _ = json.Marshal(login)
	if _, err := secretStore(mcpLoginDir(address), "", raw); err != nil {
		t.Fatal(err)
	}
	service.refuses = true
	connect(first, "4", 1)

	// Removing the server takes every account's sign-in.
	if err := removeSharedMCP("docs"); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{mainAccount, "work"} {
		if _, err := os.Stat(mcpAccountDir(address, account)); err == nil {
			t.Errorf("the sign-in of %s outlived its server", account)
		}
	}
}
