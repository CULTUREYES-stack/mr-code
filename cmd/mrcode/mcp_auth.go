package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// mcpLogin is a server sign-in kept in the system credential store: the
// token and what is needed to refresh it without asking again.
type mcpLogin struct {
	Token        *oauth2.Token
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	AuthStyle    oauth2.AuthStyle
	Scopes       []string
	RedirectURL  string
}

func mcpLoginDir(endpoint string) string { return mcpAccountDir(endpoint, mainAccount) }

// mainAccount is the account a server uses where no other was picked.
const mainAccount = "main"

// mcpAccountDir is where one account's sign-in to a server is kept.
func mcpAccountDir(endpoint, account string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	key := strings.TrimRight(endpoint, "/")
	if account != mainAccount {
		key += "\n" + account
	}
	return filepath.Join(config, "mrcode", "mcp-sign-in", fmt.Sprintf("%x", sha256.Sum256([]byte(key))))
}

// mcpAccounts are the accounts the owner named for a server, main first.
func mcpAccounts(endpoint string) []string {
	named, _ := os.ReadFile(filepath.Join(mcpLoginDir(endpoint), "accounts"))
	return append([]string{mainAccount}, strings.Fields(string(named))...)
}

// mcpAccountPath keeps which account this project uses for a server.
func (m *model) mcpAccountPath(name string) string {
	return filepath.Join(m.settingsDir(), "mcps", name+".account")
}

func (m *model) mcpAccount(name string) string {
	picked, _ := os.ReadFile(m.mcpAccountPath(name))
	return cmp.Or(strings.TrimSpace(string(picked)), mainAccount)
}

// mcpAddress is the address of a server that signs in, or "" for one that
// runs here or uses a key.
func (m *model) mcpAddress(name string) string {
	profile, ok := m.mcpProfileOf(name, discoverMCPHere(m))
	if server, connected := m.mcpClients[name]; connected {
		profile, ok = server.profile, true
	}
	if !ok || profile.URL == "" || profile.TokenEnv != "" || len(profile.Headers) > 0 {
		return ""
	}
	if address, err := expandWith(profile.URL, keptMCPKeys(name)); err == nil {
		return address
	}
	return profile.URL
}

// signedIn reports whether an account's sign-in is kept on this computer.
func signedIn(endpoint, account string) bool {
	return fileReadable(filepath.Join(mcpAccountDir(endpoint, account), "remembered-provider"))
}

// forgetLogin takes a kept sign-in off this computer.
func forgetLogin(dir string) {
	if _, err := os.Stat(dir); dir == "" || err != nil {
		return
	}
	_, _ = secretStore(dir, "Mr. Code MCP sign-in", []byte("{}"))
	_ = os.RemoveAll(dir)
}

// mcpUseAccount makes this project use one of the owner's accounts for a
// server, and connects with it; an account not signed in yet opens the browser.
func (m *model) mcpUseAccount(name, account string) tea.Cmd {
	endpoint := m.mcpAddress(name)
	if endpoint == "" {
		m.mcpNotice("MCP servers", name+" has no sign-in to switch: it runs on this computer, uses a key, or is not in your list.")
		return nil
	}
	if !mcpAlias.MatchString(account) {
		m.mcpNotice("MCP servers", "Name the account in lowercase letters, digits, hyphens and underscores, such as work.")
		return nil
	}
	if known := mcpAccounts(endpoint); !slices.Contains(known, account) {
		if err := writeState(filepath.Join(mcpLoginDir(endpoint), "accounts"), []byte(strings.Join(append(known[1:], account), "\n")), false); err != nil {
			m.mcpNotice("MCP servers", "The account could not be kept: "+err.Error())
			return nil
		}
	}
	if err := writeState(m.mcpAccountPath(name), []byte(account), false); err != nil {
		m.mcpNotice("MCP servers", "The account could not be kept: "+err.Error())
		return nil
	}
	closes := m.dropServer(name)
	if !signedIn(endpoint, account) {
		m.mcpNotice("MCP servers", "Signing in to "+name+" as "+account+". Check on the page which account it shows: a browser already signed in may offer the other one.")
	}
	return tea.Batch(closes, m.mcpCommand("/mcp connect "+name))
}

// mcpSignOut forgets the sign-in this project uses for a server.
func (m *model) mcpSignOut(name string) tea.Cmd {
	endpoint, account := m.mcpAddress(name), m.mcpAccount(name)
	if endpoint == "" || !signedIn(endpoint, account) {
		m.mcpNotice("MCP servers", name+" has no sign-in kept here.")
		return nil
	}
	closes := m.dropServer(name)
	dir := mcpAccountDir(endpoint, account)
	if account == mainAccount {
		// The folder also holds the names of the other accounts.
		_, _ = secretStore(dir, "Mr. Code MCP sign-in", []byte("{}"))
		_ = os.Remove(filepath.Join(dir, "remembered-provider"))
	} else {
		forgetLogin(dir)
	}
	m.mcpNotice("MCP servers", "Signed out of "+name+" · account "+account+", in every project that uses it. A window still open keeps it until it closes. To end it at the service too, remove Mr. Code in that account's own settings.")
	return closes
}

// dropServer takes a connected server out of the conversation.
func (m *model) dropServer(name string) tea.Cmd {
	server, ok := m.mcpClients[name]
	if !ok {
		return nil
	}
	delete(m.mcpClients, name)
	for qualified := range server.labels {
		delete(m.mcpLabels, qualified)
	}
	m.shareConnected()
	return func() tea.Msg {
		if server.session != nil {
			_ = server.session.Close()
		}
		return nil
	}
}

// mcpAccountMenu lists the accounts of a server, for this project.
func (m *model) mcpAccountMenu(name string) {
	endpoint, now := m.mcpAddress(name), m.mcpAccount(name)
	if endpoint == "" {
		m.mcpUseAccount(name, now) // says why there is none
		return
	}
	var items []menuItem
	for _, account := range mcpAccounts(endpoint) {
		detail := "not signed in · picking it opens your browser"
		if signedIn(endpoint, account) {
			detail = "signed in · it renews itself"
		}
		if account == now {
			detail = "used in this project · " + detail
		}
		items = append(items, menuItem{label: account, detail: detail, pick: runChoice("/mcp account " + name + " " + account)})
	}
	items = append(items, menuItem{label: "Another account…", detail: "give it a name of your own, such as work; only this project changes to it", pick: typeCommand("/mcp account " + name + " ")})
	if signedIn(endpoint, now) {
		items = append(items, menuItem{label: "Sign out of " + now, detail: "in every project that uses it", pick: runChoice("/mcp signout " + name)})
	}
	m.openMenu(name+" · accounts", items)
}

// savingSource keeps every new token, so a refreshed sign-in survives a
// restart.
type savingSource struct {
	mu    sync.Mutex
	inner oauth2.TokenSource
	last  string
	login mcpLogin
	dir   string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	token, err := s.inner.Token()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// After a sign-out, a connection still open somewhere does not bring it back.
	if token.AccessToken != s.last && s.dir != "" && fileReadable(filepath.Join(s.dir, "remembered-provider")) {
		s.last = token.AccessToken
		s.login.Token = token
		if data, err := json.Marshal(s.login); err == nil {
			_, err = secretStore(s.dir, "Mr. Code MCP sign-in", data)
			logEvent("mcp", "keep the sign-in", err)
		}
	}
	return token, nil
}

func loginSource(login mcpLogin, dir string) oauth2.TokenSource {
	config := oauth2.Config{ClientID: login.ClientID, ClientSecret: login.ClientSecret, Scopes: login.Scopes, RedirectURL: login.RedirectURL,
		Endpoint: oauth2.Endpoint{AuthURL: login.AuthURL, TokenURL: login.TokenURL, AuthStyle: login.AuthStyle}}
	return &savingSource{inner: config.TokenSource(context.Background(), login.Token), last: login.Token.AccessToken, login: login, dir: dir}
}

// mcpSignIn signs in to a remote server the way other agents do: the server
// says it needs a sign-in, the browser opens its page, the person approves,
// and the token is kept and refreshed. When browser is false (a server
// starting with the project), a needed sign-in is reported instead.
func (m *model) mcpSignIn(name, endpoint string, browser bool) (auth.OAuthHandler, error) {
	account := m.mcpAccount(name)
	dir := mcpAccountDir(endpoint, account)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	config := &auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Mr. Code", RedirectURIs: []string{redirect}, GrantTypes: []string{"authorization_code", "refresh_token"},
			ResponseTypes: []string{"code"}, TokenEndpointAuthMethod: "none",
		}},
		RedirectURL:         redirect,
		RequestRefreshToken: true,
		NewTokenSource: func(ctx context.Context, c *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			login := mcpLogin{Token: token, ClientID: c.ClientID, ClientSecret: c.ClientSecret, AuthURL: c.Endpoint.AuthURL, TokenURL: c.Endpoint.TokenURL, AuthStyle: c.Endpoint.AuthStyle, Scopes: c.Scopes, RedirectURL: c.RedirectURL}
			if data, err := json.Marshal(login); err == nil {
				_, err = secretStore(dir, "Mr. Code MCP sign-in", data)
				logEvent("mcp", "keep the sign-in", err)
				if err != nil && m.notify != nil {
					m.notify("This computer's credential store did not keep the sign-in to " + name + ": it is asked for again next time.")
				}
			}
			return loginSource(login, dir), nil
		},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			if !browser {
				return nil, errors.New("sign-in needed: /mcp connect " + name + " opens it in your browser")
			}
			page := args.URL
			if account != mainAccount && !strings.Contains(page, "prompt=") {
				page += "&prompt=select_account" // ask which account, where the service can
			}
			return m.browserSignIn(ctx, name, port, page)
		},
	}
	if raw, err := secretStore(dir, "", nil); err == nil {
		var login mcpLogin
		if json.Unmarshal(raw, &login) == nil && login.Token != nil {
			source := loginSource(login, dir)
			// One the service no longer takes is asked for again, not retried forever.
			var refused *oauth2.RetrieveError
			if _, err := source.Token(); !browser || !errors.As(err, &refused) {
				config.InitialTokenSource = source
			}
		}
	}
	return auth.NewAuthorizationCodeHandler(config)
}

// browserSignIn opens the sign-in page and waits for the server's answer on
// this computer only.
func (m *model) browserSignIn(ctx context.Context, name string, port int, page string) (*auth.AuthorizationResult, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	state := ""
	if asked, err := url.Parse(page); err == nil {
		state = asked.Query().Get("state")
	}
	answer := make(chan *auth.AuthorizationResult, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		// Only the page opened here knows the state; another program's answer
		// must not end the sign-in.
		if q.Get("state") != state {
			http.Error(w, "This is not the sign-in Mr. Code opened.", http.StatusBadRequest)
			return
		}
		if q.Get("code") == "" {
			fmt.Fprintln(w, "Sign-in was not completed: "+q.Get("error")+". You can close this page.")
			select {
			case answer <- nil:
			default:
			}
			return
		}
		fmt.Fprintln(w, "Signed in to "+name+". You can close this page and go back to Mr. Code.")
		select {
		case answer <- &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}:
		default:
		}
	})}
	go server.Serve(listener)
	defer server.Close()
	if m.notify != nil {
		m.notify(name + " needs you to sign in. Your browser is opening the page; if it does not, open:\n" + page)
	}
	openPage(page)
	wait, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	select {
	case result := <-answer:
		if result == nil {
			return nil, errors.New("sign-in was not completed")
		}
		return result, nil
	case <-wait.Done():
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("sign-in did not finish within 5 minutes")
	}
}

func openBrowser(page string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", page)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", page)
	default:
		cmd = exec.Command("xdg-open", page)
	}
	_ = cmd.Start()
}
