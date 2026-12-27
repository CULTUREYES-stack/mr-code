package main

import (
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
	"strings"
	"sync"
	"time"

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

func mcpLoginDir(endpoint string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "mcp-sign-in", fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(endpoint, "/")))))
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
	if token.AccessToken != s.last && s.dir != "" {
		s.last = token.AccessToken
		s.login.Token = token
		if data, err := json.Marshal(s.login); err == nil {
			_, err = keepSecret(s.dir, "Mr. Code MCP sign-in", data)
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
	dir := mcpLoginDir(endpoint)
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
				_, err = keepSecret(dir, "Mr. Code MCP sign-in", data)
				logEvent("mcp", "keep the sign-in", err)
				if err != nil && m.notify != nil {
					m.notify("This computer's credential store did not keep the sign-in to " + name + ": it is asked for again next time.")
				}
			}
			return loginSource(login, dir), nil
		},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			if !browser {
				return nil, errors.New("sign-in needed: /mcps connect " + name + " opens it in your browser")
			}
			return m.browserSignIn(ctx, name, port, args.URL)
		},
	}
	if raw, err := keepSecret(dir, "", nil); err == nil {
		var login mcpLogin
		if json.Unmarshal(raw, &login) == nil && login.Token != nil {
			config.InitialTokenSource = loginSource(login, dir)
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
