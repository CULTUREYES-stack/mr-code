package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// LookAction asks before the app is opened and used.
const LookAction = "Look at the app"

// OwnPages names the project's own page files on the approval.
const OwnPages = "This project's own pages"

// lookStart is how long a started app may take to answer at its address.
var lookStart = 3 * time.Minute

// begunKey holds what RunCommand calls once the command may run.
type begunKey struct{}

// dragTo says where a drag ends.
const dragTo = "For drag: where to let go, by the words on it or a CSS selector; or how far in pixels, right and down, such as 120,0"

type lookStep struct {
	Do   string `json:"do"`
	On   string `json:"on"`
	To   string `json:"to"`
	Text string `json:"text"`
	// file is the whole path of what an upload gives, checked before.
	file string
}

func (s lookStep) String() string {
	words := []string{s.Do}
	if s.On != "" {
		words = append(words, fmt.Sprintf("%q", s.On))
	}
	if s.To != "" {
		words = append(words, "to", fmt.Sprintf("%q", s.To))
	}
	if s.Text != "" {
		words = append(words, fmt.Sprintf("%q", s.Text))
	}
	return strings.Join(words, " ")
}

// lookTool opens the app being built in a private browser without a window,
// uses it, and brings back what a person would see.
func (p *Project) lookTool() agent.Tool {
	words := func(text string) map[string]any { return map[string]any{"type": "string", "description": text} }
	return tool("look_at_app", "Open the app being built, use it, and see it: a picture, its words, its errors.\n- A private browser: only this computer's addresses and the project's pages.\n- "+WebsiteBrowser+"\n- start: the command that runs the app. It stops after the look.\n- show: opens it in the owner's browser too, to see the finished work. The app runs by itself: start it with run_command in the background first.\n- One walk for the whole app: go through all its screens in steps, with a picture step at each. Each look begins fresh; the last screen is always pictured.\n- A phone app: its web version at phone size. Say that a real phone was not seen.", map[string]any{
		"type": "object", "required": []string{"address"}, "additionalProperties": false,
		"properties": map[string]any{
			"address": words("The app's address on this computer (http://localhost:5173/settings), or the path of an HTML file in the project"),
			"start":   words("The command that starts the app, when it is not running yet"),
			"show":    map[string]any{"type": "boolean", "description": "Open it for the owner as well"},
			"size":    map[string]any{"type": "string", "enum": []string{"computer", "phone"}},
			"steps": map[string]any{"type": "array", "description": "What to do in the app, in order", "items": map[string]any{
				"type": "object", "required": []string{"do"}, "additionalProperties": false, "properties": map[string]any{
					"do":   map[string]any{"type": "string", "enum": []string{"click", "type", "press", "scroll", "hover", "drag", "wait", "picture"}},
					"to":   words(dragTo),
					"on":   words("For click, type, hover and drag: the words on the button, link or field, or a CSS selector. For scroll: what to bring into view; empty goes one screen down"),
					"text": words("What to type; the key to press (Enter, Tab, Escape); or the seconds to wait"),
				}}},
		}}, p.look)
}

func (p *Project) look(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Address, Start, Size string
		Show                 bool
		Steps                []lookStep
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	refuse := func(text string) (agent.ToolResult, error) {
		return agent.ToolResult{Content: text, IsError: true}, nil
	}
	if p.Launch {
		return refuse(ErrNoProject.Error())
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("looking at the app needs the owner's approval")
	}
	if a.Show && strings.TrimSpace(a.Start) != "" {
		return refuse("Not opened: start stops the app after the look, so the owner would find nothing there. Start it with run_command in the background, then show it without start.")
	}
	browser := findBrowser()
	if browser == "" {
		return refuse("Not seen: there is no Chrome, Chromium, Edge or Brave on this computer, and Mr. Code looks through one of them. Tell the owner that nobody has seen the app on a screen.")
	}
	a.Address = strings.TrimSpace(a.Address)
	if host, _, _ := strings.Cut(strings.SplitN(a.Address, "/", 2)[0], ":"); !strings.Contains(a.Address, "://") && onThisComputer(host) {
		a.Address = "http://" + a.Address
	}
	address, where, shown := a.Address, "", a.Address
	if target, err := url.Parse(a.Address); err == nil && (target.Scheme == "http" || target.Scheme == "https") {
		if !onThisComputer(target.Hostname()) || target.User != nil {
			return refuse("Not opened: this looks only at an app on this computer, such as http://localhost:3000. Use web_fetch to read a page on the internet. " + WebsiteBrowser)
		}
		where = target.Scheme + "://" + target.Host + " · " + target.RequestURI()
	} else {
		file, err := p.resolve(a.Address, false)
		if err != nil {
			return refuse("Not opened: " + err.Error() + ". Give an address on this computer or an HTML file in the project.")
		}
		served, stop, err := p.servePages()
		if err != nil {
			return agent.ToolResult{}, err
		}
		defer stop()
		if p.Private(filepath.ToSlash(a.Address)) {
			return refuse("Not opened: that file is private.")
		}
		rel, err := filepath.Rel(p.Root, file)
		if err != nil {
			return agent.ToolResult{}, err
		}
		rel = filepath.ToSlash(rel)
		address, where, shown = served+(&url.URL{Path: "/" + rel}).EscapedPath(), OwnPages+" · "+rel, file
		// The system runs some files when they are opened: only a page is shown.
		if ext := strings.ToLower(filepath.Ext(file)); a.Show && ext != ".html" && ext != ".htm" {
			return refuse("Not opened: show takes an address on this computer or an HTML file.")
		}
	}
	detail := where
	if a.Size == "phone" {
		detail += "\nAt phone size"
	}
	for _, step := range a.Steps {
		detail += "\n- " + step.String()
	}
	// Shown to the owner, it opens in their own browser: that is what they answer.
	action, showing := LookAction, a.Show && p.ShowOwner != nil && !p.hidden()
	if showing {
		action, detail = OwnerBrowserAction, detail+"\nIt opens in your own browser too"
	}
	ok, err := p.ApproveCommand(ctx, action, detail)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok && showing {
		return refuse("Not opened: the owner does not want it in their browser. Look without show, and give them the address: " + shown)
	}
	if !ok {
		return refuse("The owner said no to opening the app. Nobody has seen it on a screen.")
	}

	if strings.TrimSpace(a.Start) != "" {
		if answers(ctx, address) {
			return refuse("Something already answers at " + a.Address + ". If that is this app, look again without start; if it is another program, start the app on a free port.")
		}
		before, _ := p.FileSums(ctx)
		app, refused, err := p.startApp(ctx, p.PlainCommand(a.Start), address, a.Address)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if refused != "" {
			return refuse(refused)
		}
		defer app.stop()
		seen, err := p.see(ctx, browser, address, a.Size == "phone", a.Steps)
		app.stop()
		if after, sumErr := p.FileSums(context.WithoutCancel(ctx)); err == nil && sumErr == nil && before != nil {
			if files := ChangedFiles(before, after); len(files) > 0 {
				seen.Content += "\nStarting the app changed project files: " + strings.Join(files, ", ") + "."
			}
		}
		return seen, err
	}
	if !answers(ctx, address) {
		return refuse("Nothing answers at " + a.Address + ". Give start with the command that runs the app.")
	}
	seen, err := p.see(ctx, browser, address, a.Size == "phone", a.Steps)
	if a.Show && err == nil && !seen.IsError {
		if !showing {
			seen.Content += "\nNot opened for the owner: there is no screen here. Give them the address: " + shown
		} else {
			p.ShowOwner(shown)
			seen.Content += "\nOpened in the owner's browser: " + shown
		}
	}
	return seen, err
}

func onThisComputer(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	// Many servers print 0.0.0.0, which leads here.
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// answers reports whether an app replies at an address, whatever it replies.
func answers(ctx context.Context, address string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, err := url.Parse(address)
	if err != nil {
		return false
	}
	port := target.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[target.Scheme]
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(target.Hostname(), port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// servePages serves the project's own files on this computer for one look,
// through the same checks as read_file, so a page never reaches a private
// file or one outside the project.
func (p *Project) servePages() (string, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	host := listener.Addr().String()
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if r.Host != host {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/") {
			name = path.Join(name, "index.html")
		}
		file, err := p.resolve(filepath.FromSlash(name), false)
		rel, relErr := filepath.Rel(p.Root, file)
		if err != nil || relErr != nil || p.Private(name) || p.Private(filepath.ToSlash(rel)) {
			http.NotFound(w, r)
			return
		}
		content, err := os.Open(file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer content.Close()
		info, err := content.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, filepath.Base(file), info.ModTime(), content)
	})}
	go func() { _ = server.Serve(listener) }()
	return "http://" + host, func() { _ = server.Close() }, nil
}
