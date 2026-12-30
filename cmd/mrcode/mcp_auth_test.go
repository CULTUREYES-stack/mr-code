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
	down    bool // it answers no token request
	renewed int
	ended   bool // it takes none of its tokens any more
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
			refuses, down, code := s.refuses && r.Form.Get("grant_type") == "refresh_token", s.down, r.Form.Get("code")
			if code == "" {
				s.renewed++
				code = fmt.Sprintf("%s-renewed%d", strings.TrimPrefix(r.Form.Get("refresh_token"), "again-"), s.renewed)
			}
			s.mu.Unlock()
			if down {
				w.WriteHeader(503)
				return
			}
			if refuses {
				answer(w, 401, map[string]any{"error": "invalid_client"})
				return
			}
			answer(w, 200, map[string]any{"access_token": "token-" + code, "refresh_token": "again-" + code, "token_type": "Bearer", "expires_in": 3600})
		case r.URL.Path == "/mcp":
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer token-person")
			s.mu.Lock()
			ended := s.ended
			s.mu.Unlock()
			if !ok || ended {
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

// signsInByItself keeps sign-ins in memory and has a new person approve every
// page that opens.
func signsInByItself(t *testing.T, service *signInService) *[]string {
	t.Helper()
	inner := secretStore
	secretStore = func(dir, label string, value []byte) ([]byte, error) {
		got, err := inner(dir, label, value)
		if err == nil && value != nil {
			err = writeState(filepath.Join(dir, "remembered-provider"), []byte("test"), false)
		}
		return got, err
	}
	pages := &[]string{}
	t.Cleanup(func() { openPage = openBrowser })
	openPage = func(page string) {
		*pages = append(*pages, page)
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
	return pages
}

// Each project uses its own account at the same service; switching, signing
// out and a sign-in the service refuses each touch only what they name.
func TestAServiceHasAnAccountPerProject(t *testing.T) {
	service := newSignInService(t)
	first := serverModel(t)
	pages := signsInByItself(t, service)
	address := service.URL + "/mcp"
	second := *first
	second.root, second.stateDir = t.TempDir(), t.TempDir()
	profile := mcpProfile{URL: address, browser: true}
	connect := func(m *model, want string, opened int) {
		t.Helper()
		before := len(*pages)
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
		if len(service.used) == 0 || service.used[0] != want || len(*pages)-before != opened {
			t.Fatalf("signed in as %v, wanted %s; %d pages opened, wanted %d", service.used, want, len(*pages)-before, opened)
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
	if second.mcpAccount(address) != "work" || first.mcpAccount(address) != mainAccount {
		t.Fatal("the account is not the project's own")
	}
	connect(&second, "2", 1)
	if !strings.Contains((*pages)[1], "prompt=select_account") || strings.Contains((*pages)[0], "prompt=") {
		t.Fatalf("the page does not ask which account: %v", *pages)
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
	if _, err := second.loginSource(login, mcpAccountDir(address, "work")).Token(); err != nil {
		t.Fatal(err)
	}
	if signedIn(address, "work") || !signedIn(address, mainAccount) {
		t.Fatal("signing out took the wrong one, or it came back")
	}
	connect(&second, "3", 1)

	// The service no longer takes a kept sign-in: the owner is asked again.
	raw, _ = secretStore(mcpAccountDir(address, mainAccount), "", nil)
	_ = json.Unmarshal(raw, &login)
	login.Token.Expiry = time.Now().Add(-time.Hour)
	raw, _ = json.Marshal(login)
	if _, err := secretStore(mcpAccountDir(address, mainAccount), "", raw); err != nil {
		t.Fatal(err)
	}
	service.refuses = true
	connect(first, "4", 1)

	// Removing the server takes every account's sign-in.
	if err := removeSharedMCP("docs", ""); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{mainAccount, "work"} {
		if _, err := os.Stat(mcpAccountDir(address, account)); err == nil {
			t.Errorf("the sign-in of %s outlived its server", account)
		}
	}
}

// A sign-in goes with its server, whatever way it was listed, and never comes
// back from a window that still holds it.
func TestASignInGoesWithItsServer(t *testing.T) {
	service := newSignInService(t)
	m := serverModel(t)
	config, _ := os.UserConfigDir()
	m.stateDir = filepath.Join(config, "mrcode", "projects", "one")
	t.Setenv("DOCS_HOST", service.URL)
	pages := signsInByItself(t, service)
	address := service.URL + "/mcp"
	connect := func(name string, profile mcpProfile) mcpConnection {
		t.Helper()
		profile.browser = true
		got := m.connectMCP(name, profile)
		if got.err != nil {
			t.Fatal(got.err)
		}
		t.Cleanup(func() { _ = got.connection.session.Close() })
		return got.connection
	}
	gone := func(when string) {
		t.Helper()
		for _, account := range []string{mainAccount, "work"} {
			if signedIn(address, account) {
				t.Errorf("%s: the sign-in of %s stayed", when, account)
			}
		}
		if m.mcpAccount(address) != mainAccount {
			t.Errorf("%s: the project still picks %s", when, m.mcpAccount(address))
		}
	}
	pickWork := func() {
		t.Helper()
		if err := writeState(accountPick(m.settingsDir(), address), []byte("work"), false); err != nil {
			t.Fatal(err)
		}
	}
	list := func(profile mcpProfile) {
		t.Helper()
		if err := saveSharedMCP("docs", profile); err != nil {
			t.Fatal(err)
		}
	}
	plain := mcpProfile{URL: address}

	// Another name for the same address uses the project's account, and says so.
	list(plain)
	pickWork()
	docs := connect("docs", plain)
	again := connect("docs2", plain)
	if docs.account != "work" || again.account != "work" || len(*pages) != 1 {
		t.Fatalf("accounts %q and %q, %d pages", docs.account, again.account, len(*pages))
	}
	if said := m.signsInAs("docs2", plain); !strings.Contains(said, "account work") {
		t.Fatalf("the card does not name the account: %q", said)
	}
	// Signing out closes both.
	m.mcpClients["docs"], m.mcpClients["docs2"] = docs, again
	m.mcpSignOut("docs")
	if len(m.mcpClients) != 0 || signedIn(address, "work") {
		t.Fatal("signed out, and still connected or kept")
	}

	// Removed: nothing stays, also when it was added again and signed in anew.
	connect("docs", plain)
	if err := removeSharedMCP("docs", ""); err != nil {
		t.Fatal(err)
	}
	gone("removed")

	// Its address names a setting.
	list(mcpProfile{URL: "${DOCS_HOST}/mcp"})
	connect("docs", mcpProfile{URL: "${DOCS_HOST}/mcp"})
	if err := removeSharedMCP("docs", ""); err != nil {
		t.Fatal(err)
	}
	gone("an address with a setting")

	// Its address was replaced.
	list(plain)
	connect("docs", plain)
	list(mcpProfile{URL: "https://other.test/mcp"})
	gone("a new address")
	_ = removeSharedMCP("docs", "")

	// Switched off in the list by hand.
	connect("docs", plain)
	if err := os.WriteFile(mcpFile(), []byte(`{"mcpServers":{"docs":{"url":"`+address+`","disabled":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeSharedMCP("docs", ""); err != nil {
		t.Fatal(err)
	}
	gone("switched off")

	// Defined by the project, removed there.
	connect("docs", plain)
	here := filepath.Join(m.settingsDir(), "mcps", "docs.json")
	data, _ := json.Marshal(mcpProfile{URL: address, Source: filepath.Join(m.root, ".mcp.json")})
	if err := writeState(here, data, false); err != nil {
		t.Fatal(err)
	}
	if err := removeSharedMCP("docs", here); err != nil {
		t.Fatal(err)
	}
	gone("a project's own")
}

// What keeps a sign-in is told the truth about, renewed once for all windows,
// and never shown.
func TestAKeptSignInIsOneAndPrivate(t *testing.T) {
	service := newSignInService(t)
	m := serverModel(t)
	pages := signsInByItself(t, service)
	address := service.URL + "/mcp"
	dir := mcpAccountDir(address, mainAccount)
	profile := mcpProfile{URL: address, browser: true}
	connect := func() mcpResult {
		t.Helper()
		got := m.connectMCP("docs", profile)
		if got.err == nil {
			_ = got.connection.session.Close()
		}
		return got
	}
	if got := connect(); got.err != nil {
		t.Fatal(got.err)
	}
	if err := saveSharedMCP("docs", mcpProfile{URL: address}); err != nil {
		t.Fatal(err)
	}
	old, _ := keptLogin(dir)
	if said := m.project.Hide("it echoes " + old.Token.AccessToken + " and " + old.Token.RefreshToken); strings.Contains(said, "person") {
		t.Fatalf("a token shows: %s", said)
	}
	old.Token.Expiry = time.Now().Add(-time.Hour)
	if err := keepLogin(dir, old); err != nil {
		t.Fatal(err)
	}

	// Two windows with the same expired token: the second takes the renewed one.
	copied := *old.Token
	other := old
	other.Token = &copied
	a, b := m.loginSource(old, dir), m.loginSource(other, dir)
	one, err := a.Token()
	if err != nil {
		t.Fatal(err)
	}
	two, err := b.Token()
	if err != nil || two.AccessToken != one.AccessToken || service.renewed != 1 {
		t.Fatalf("renewed %d times: %v", service.renewed, err)
	}

	// The service is down for a moment: the sign-in stays and no page opens.
	expired, _ := keptLogin(dir)
	expired.Token.Expiry = time.Now().Add(-time.Hour)
	if err := keepLogin(dir, expired); err != nil {
		t.Fatal(err)
	}
	service.down = true
	before := len(*pages)
	if got := connect(); got.err == nil || len(*pages) != before || !signedIn(address, mainAccount) {
		t.Fatalf("a passing failure asked again: %v, %d pages", got.err, len(*pages)-before)
	}
	service.down = false

	// The credential store refuses: nobody is told it is signed out.
	keeps := secretStore
	secretStore = func(dir, label string, value []byte) ([]byte, error) {
		if value != nil {
			return nil, fmt.Errorf("locked")
		}
		return keeps(dir, label, value)
	}
	m.mcpSignOut("docs")
	if !signedIn(address, mainAccount) || removeSharedMCP("docs", "") == nil {
		t.Fatal("the store refused, and it was called done")
	}
	if _, listed := listedMCP("docs"); !listed {
		t.Fatal("the server left the list and its sign-in stayed")
	}
	secretStore = keeps

	// Signed out here and in again as someone else: an older window's renewal
	// does not take its place.
	m.mcpSignOut("docs")
	if got := connect(); got.err != nil {
		t.Fatal(got.err)
	}
	now, _ := keptLogin(dir)
	if _, err := m.loginSource(expired, dir).Token(); err != nil {
		t.Fatal(err)
	}
	if kept, _ := keptLogin(dir); kept.ID != now.ID || kept.Token.AccessToken != now.Token.AccessToken {
		t.Fatal("an older sign-in took the new one's place")
	}

	// A sign-in page that is no web page is never opened.
	for page, safe := range map[string]bool{"https://a.test/x": true, "http://127.0.0.1:1/x": true, "http://a.test/x": false, "file://localhost/x": false, "vnc://127.0.0.1": false} {
		if u, _ := url.Parse(page); webAddress(u) != safe {
			t.Errorf("%s: safe is %v", page, !safe)
		}
	}
}

// A window still connected does not sign in again by itself after a sign-out
// somewhere else.
func TestAnOpenWindowStaysSignedOut(t *testing.T) {
	service := newSignInService(t)
	m := serverModel(t)
	pages := signsInByItself(t, service)
	address := service.URL + "/mcp"
	if got := m.connectMCP("docs", mcpProfile{URL: address, browser: true}); got.err != nil {
		t.Fatal(got.err)
	} else {
		defer got.connection.session.Close()
		if err := forgetLogin(address, mainAccount); err != nil {
			t.Fatal(err)
		}
		service.mu.Lock()
		service.ended = true
		service.mu.Unlock()
		before := len(*pages)
		_, err := listMCPPrompts(m.mcpContext, got.connection.session)
		if err == nil || !strings.Contains(err.Error(), "signed out") || len(*pages) != before || signedIn(address, mainAccount) {
			t.Fatalf("it signed in again: %v, %d pages", err, len(*pages)-before)
		}
	}
}

// Two windows never renew a sign-in at once.
func TestOneWindowRenewsAtATime(t *testing.T) {
	dir := t.TempDir()
	free := (&savingSource{dir: dir}).alone()
	in := make(chan struct{})
	go func() {
		defer (&savingSource{dir: dir}).alone()()
		close(in)
	}()
	select {
	case <-in:
		t.Fatal("the second did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	free()
	select {
	case <-in:
	case <-time.After(5 * time.Second):
		t.Fatal("the second never went on")
	}
}
