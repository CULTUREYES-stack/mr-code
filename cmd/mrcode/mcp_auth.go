package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// mcpLogin is a server sign-in kept in the system credential store: the
// token and what is needed to refresh it without asking again.
type mcpLogin struct {
	// ID tells one sign-in from a later one to the same account.
	ID           string
	Token        *oauth2.Token
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	AuthStyle    oauth2.AuthStyle
	Scopes       []string
	RedirectURL  string
}

// mainAccount is the account a service uses where no other was picked.
const mainAccount = "main"

const signInLabel = "Mr. Code MCP sign-in"

// serviceKey names a service by its address, whatever servers are called.
func serviceKey(address, account string) string {
	key := strings.TrimRight(address, "/")
	if account != mainAccount {
		key += "\n" + account
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// mcpAccountDir is where one account's sign-in to a service is kept. The main
// one also holds a file named for each account signed in to.
func mcpAccountDir(address, account string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "mcp-sign-in", serviceKey(address, account))
}

func accountFile(address, account string) string {
	return filepath.Join(mcpAccountDir(address, mainAccount), "account-"+account)
}

// mcpAccounts are the accounts signed in to at a service, main first.
func mcpAccounts(address string) []string {
	accounts := []string{mainAccount}
	files, _ := filepath.Glob(accountFile(address, "*"))
	for _, file := range files {
		accounts = append(accounts, strings.TrimPrefix(filepath.Base(file), "account-"))
	}
	return accounts
}

// accountPick keeps which account a project uses at a service.
func accountPick(settings, address string) string {
	return filepath.Join(settings, "mcps", serviceKey(address, mainAccount)+".account")
}

func (m *model) mcpAccount(address string) string {
	picked, _ := os.ReadFile(accountPick(m.settingsDir(), address))
	return cmp.Or(strings.TrimSpace(string(picked)), mainAccount)
}

// signInAddress is a server's own address, and whether it signs in there: one
// with a key or on the older SSE protocol does not.
func signInAddress(name string, p mcpProfile) (address string, signs bool) {
	if p.URL == "" || len(p.Command) != 0 {
		return "", false
	}
	address = p.URL
	if mcpVariable.MatchString(address) {
		if filled, err := expandWith(address, keptMCPKeys(name)); err == nil {
			address = filled
		}
	}
	return address, p.TokenEnv == "" && len(p.Headers) == 0 && p.Transport != "sse"
}

// mcpSignsIn is that for a server by name, with the account it uses: the one
// a connected server signed in with, else this project's.
func (m *model) mcpSignsIn(name string) (address, account string, signs bool) {
	if server, connected := m.mcpClients[name]; connected {
		address, _ = signInAddress(name, server.profile)
		if address == "" {
			return "", "", false
		}
		return address, cmp.Or(server.account, m.mcpAccount(address)), server.account != ""
	}
	profile, _ := m.mcpProfileOf(name, discoverMCPHere(m))
	if address, signs = signInAddress(name, profile); address == "" {
		return "", "", false
	}
	return address, m.mcpAccount(address), signs
}

// signsInAs says on a server's card which kept sign-in it would use.
func (m *model) signsInAs(name string, profile mcpProfile) string {
	address, signs := signInAddress(name, profile)
	if account := m.mcpAccount(address); signs && signedIn(address, account) {
		return "\nIt uses the sign-in kept for this address: account " + account
	}
	return ""
}

// signedIn reports whether an account's sign-in is kept on this computer.
func signedIn(address, account string) bool {
	return fileReadable(filepath.Join(mcpAccountDir(address, account), "remembered-provider"))
}

// keptLogin reads a sign-in; none is there after a sign-out.
func keptLogin(dir string) (login mcpLogin, ok bool) {
	raw, err := secretStore(dir, "", nil)
	return login, err == nil && json.Unmarshal(raw, &login) == nil && login.Token != nil
}

// forgetLogin takes a kept sign-in off this computer. When the credential
// store refuses, it stays listed, so it can be tried again.
func forgetLogin(address, account string) error {
	dir := mcpAccountDir(address, account)
	if dir == "" || !signedIn(address, account) {
		return nil
	}
	if _, err := secretStore(dir, signInLabel, []byte("{}")); err != nil {
		return err
	}
	dropSecret(dir)
	_ = os.Remove(filepath.Join(dir, "provider.dpapi"))
	_ = os.Remove(filepath.Join(dir, "renew.lock"))
	err := os.Remove(filepath.Join(dir, "remembered-provider"))
	_ = os.Remove(dir) // the main one stays while it names other accounts
	return err
}

// forgetService takes every account's sign-in to a service off this computer,
// and each project's pick of one.
func forgetService(address string) error {
	var failed error
	for _, account := range mcpAccounts(address) {
		if err := forgetLogin(address, account); err != nil {
			failed = err
			continue
		}
		_ = os.Remove(accountFile(address, account))
	}
	if failed != nil {
		return failed
	}
	_ = os.Remove(mcpAccountDir(address, mainAccount))
	for _, settings := range settingsDirs() {
		_ = os.Remove(accountPick(settings, address))
	}
	return nil
}

// mcpUseAccount makes this project use one of the owner's accounts for a
// server, and connects with it; an account not signed in yet opens the browser.
func (m *model) mcpUseAccount(name, account string) tea.Cmd {
	address, _, signs := m.mcpSignsIn(name)
	if !signs {
		m.mcpNotice("MCP servers", name+" has no sign-in to switch: it runs on this computer, uses a key, asked for none, or is not in your list.")
		return nil
	}
	if !mcpAlias.MatchString(account) {
		m.mcpNotice("MCP servers", "Name the account in lowercase letters, digits, hyphens and underscores, such as work.")
		return nil
	}
	if err := writeState(accountPick(m.settingsDir(), address), []byte(account), false); err != nil {
		m.mcpNotice("MCP servers", "The account could not be kept: "+err.Error())
		return nil
	}
	closes := m.dropServer(name)
	if !signedIn(address, account) {
		m.mcpNotice("MCP servers", "Signing in to "+name+" as "+account+". Check on the page which account it shows: a browser already signed in may offer the other one.")
	}
	return tea.Batch(closes, m.mcpCommand("/mcp connect "+name))
}

// mcpSignOut forgets the sign-in a server uses here.
func (m *model) mcpSignOut(name string) tea.Cmd {
	address, account, _ := m.mcpSignsIn(name)
	if address == "" || !signedIn(address, account) {
		m.mcpNotice("MCP servers", name+" has no sign-in kept here.")
		return nil
	}
	if err := forgetLogin(address, account); err != nil {
		m.mcpNotice("MCP servers", "Not signed out: the sign-in to "+name+" is still on this computer. "+err.Error()+".")
		return nil
	}
	var closes []tea.Cmd
	for _, other := range slices.Sorted(maps.Keys(m.mcpClients)) {
		if at, as, signs := m.mcpSignsIn(other); signs && as == account && serviceKey(at, as) == serviceKey(address, account) {
			closes = append(closes, m.dropServer(other))
		}
	}
	m.mcpNotice("MCP servers", "Signed out of "+name+" · account "+account+", in every project that uses it. A window still open keeps it until it closes. To end it at the service too, remove Mr. Code in that account's own settings.")
	return tea.Batch(closes...)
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
	address, now, signs := m.mcpSignsIn(name)
	if !signs {
		m.mcpUseAccount(name, now) // says why there is none
		return
	}
	accounts := mcpAccounts(address)
	if !slices.Contains(accounts, now) {
		accounts = append(accounts, now)
	}
	var items []menuItem
	for _, account := range accounts {
		detail := "not signed in · picking it opens your browser"
		if signedIn(address, account) {
			detail = "signed in · it renews itself"
		}
		if account == now {
			detail = "used in this project · " + detail
		}
		items = append(items, menuItem{label: account, detail: detail, pick: runChoice("/mcp account " + name + " " + account)})
	}
	items = append(items, menuItem{label: "Another account…", detail: "give it a name of your own, such as work; only this project changes to it", pick: typeCommand("/mcp account " + name + " ")})
	if signedIn(address, now) {
		items = append(items, menuItem{label: "Sign out of " + now, detail: "in every project that uses it", pick: runChoice("/mcp signout " + name)})
	}
	m.openMenu(name+" · accounts", items)
}

// savingSource renews a sign-in and keeps every new token. Windows share what
// is kept: each reads it before renewing, and only the sign-in it started with
// is ever written back.
type savingSource struct {
	mu    sync.Mutex
	login mcpLogin
	dir   string
	hide  func(string)
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login.Token.Valid() || s.takeKept() && s.login.Token.Valid() {
		return s.login.Token, nil
	}
	defer s.alone()()
	if s.takeKept() && s.login.Token.Valid() {
		return s.login.Token, nil
	}
	token, err := s.renew()
	if err != nil && s.takeKept() { // another window renewed it meanwhile
		if token = s.login.Token; !token.Valid() {
			token, err = s.renew()
		} else {
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	s.login.Token = token
	s.hideTokens()
	if kept, ok := keptLogin(s.dir); ok && kept.ID == s.login.ID {
		logEvent("mcp", "keep the sign-in", keepLogin(s.dir, s.login))
	}
	return token, nil
}

// alone keeps two windows from renewing at once: a service may take a renewal
// only once. It waits as long as one renewal may take, then goes on.
func (s *savingSource) alone() func() {
	file, err := os.OpenFile(filepath.Join(s.dir, "renew.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	for until := time.Now().Add(20 * time.Second); tools.LockFile(file.Fd()) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(until) {
			return func() { _ = file.Close() }
		}
	}
	return func() { tools.UnlockFile(file) }
}

// takeKept takes over a newer token of the same sign-in.
func (s *savingSource) takeKept() bool {
	kept, ok := keptLogin(s.dir)
	if !ok || kept.ID != s.login.ID || kept.Token.AccessToken == s.login.Token.AccessToken {
		return false
	}
	s.login = kept
	s.hideTokens()
	return true
}

func (s *savingSource) renew() (*oauth2.Token, error) {
	config := oauth2.Config{ClientID: s.login.ClientID, ClientSecret: s.login.ClientSecret, Scopes: s.login.Scopes, RedirectURL: s.login.RedirectURL,
		Endpoint: oauth2.Endpoint{AuthURL: s.login.AuthURL, TokenURL: s.login.TokenURL, AuthStyle: s.login.AuthStyle}}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: 20 * time.Second})
	return config.TokenSource(ctx, s.login.Token).Token()
}

func (s *savingSource) hideTokens() {
	s.hide(s.login.Token.AccessToken)
	s.hide(s.login.Token.RefreshToken)
}

func keepLogin(dir string, login mcpLogin) error {
	data, err := json.Marshal(login)
	if err == nil {
		_, err = secretStore(dir, signInLabel, data)
	}
	return err
}

func (m *model) loginSource(login mcpLogin, dir string) *savingSource {
	source := &savingSource{login: login, dir: dir, hide: m.project.HideSignIn}
	source.hideTokens()
	return source
}

// signInEnded reports a sign-in only the owner can renew. Any other failure,
// such as a service that is down, passes by itself.
func signInEnded(login mcpLogin, err error) bool {
	var refused *oauth2.RetrieveError
	if errors.As(err, &refused) {
		return slices.Contains([]string{"invalid_grant", "invalid_client", "unauthorized_client"}, refused.ErrorCode)
	}
	return err != nil && login.Token.RefreshToken == ""
}

// mcpSignIn signs in to a remote server the way other agents do: the server
// says it needs a sign-in, the browser opens its page, the person approves,
// and the token is kept and refreshed. When browser is false (a server
// starting with the project), a needed sign-in is reported instead.
func (m *model) mcpSignIn(name, address, account string, browser bool) (auth.OAuthHandler, error) {
	dir := mcpAccountDir(address, account)
	var mine atomic.Value // the ID of the kept sign-in this connection uses
	// One listener from the start: the redirect names its port, and it stays
	// bound until the callback comes back.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	config := &auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Mr. Code", RedirectURIs: []string{redirect}, GrantTypes: []string{"authorization_code", "refresh_token"},
			ResponseTypes: []string{"code"}, TokenEndpointAuthMethod: "none",
		}},
		RedirectURL:         redirect,
		RequestRefreshToken: true,
		NewTokenSource: func(ctx context.Context, c *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			login := mcpLogin{ID: rand.Text(), Token: token, ClientID: c.ClientID, ClientSecret: c.ClientSecret, AuthURL: c.Endpoint.AuthURL, TokenURL: c.Endpoint.TokenURL, AuthStyle: c.Endpoint.AuthStyle, Scopes: c.Scopes, RedirectURL: c.RedirectURL}
			err := keepLogin(dir, login)
			if err == nil && account != mainAccount {
				err = writeState(accountFile(address, account), nil, false)
			}
			logEvent("mcp", "keep the sign-in", err)
			if err == nil {
				mine.Store(login.ID)
			} else if m.notify != nil {
				m.notify("This computer's credential store did not keep the sign-in to " + name + ": it is asked for again next time.")
			}
			return m.loginSource(login, dir), nil
		},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			if !browser {
				return nil, errors.New("sign-in needed: /mcp connect " + name + " opens it in your browser")
			}
			if id, held := mine.Load().(string); held {
				if kept, ok := keptLogin(dir); !ok || kept.ID != id {
					return nil, errors.New("signed out in another window: /mcp disconnect " + name + ", then /mcp connect " + name)
				}
			}
			page, err := url.Parse(args.URL)
			if err != nil || !webAddress(page) {
				return nil, errors.New("its sign-in page is not a secure web address")
			}
			if q := page.Query(); account != mainAccount && !q.Has("prompt") {
				q.Set("prompt", "select_account") // ask which account, where the service can
				page.RawQuery = q.Encode()
			}
			return m.browserSignIn(ctx, name, listener, page)
		},
	}
	if login, ok := keptLogin(dir); ok {
		source := m.loginSource(login, dir)
		if _, err := source.Token(); !signInEnded(source.login, err) {
			config.InitialTokenSource = source
			mine.Store(login.ID)
		}
	}
	handler, err := auth.NewAuthorizationCodeHandler(config)
	if err != nil || !browser {
		listener.Close()
	}
	return handler, err
}

// browserSignIn opens the sign-in page and waits for the server's answer on
// this computer only, on the listener already bound for its redirect.
func (m *model) browserSignIn(ctx context.Context, name string, listener net.Listener, page *url.URL) (*auth.AuthorizationResult, error) {
	state := page.Query().Get("state")
	answer := make(chan *auth.AuthorizationResult, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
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
		m.notify(name + " needs you to sign in at " + page.Host + ". Your browser is opening the page; if it does not, open:\n" + page.String())
	}
	openPage(page.String())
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

// webAddress reports an address safe to send a sign-in to: https, or http on
// this computer.
func webAddress(u *url.URL) bool {
	return u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()))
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
