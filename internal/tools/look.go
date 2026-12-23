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
	return tool("look_at_app", "Open the app being built, use it as a person would, and see it: you get a picture of the screen, its words, and the errors the page reported.\n- It runs in a private browser without a window, so the owner's own screen, browser and logins are never touched.\n- Only addresses on this computer and the project's own pages open.\n- "+WebsiteBrowser+"\n- Give start when the app needs a command to run; it is stopped after the look.\n- Each look begins fresh, so put everything to do before the picture in steps.\n- For a phone app, look at its web version when it has one, at phone size, and tell the owner that a real phone was not seen.", map[string]any{
		"type": "object", "required": []string{"address"}, "additionalProperties": false,
		"properties": map[string]any{
			"address": words("The app's address on this computer (http://localhost:5173/settings), or the path of an HTML file in the project"),
			"start":   words("The command that starts the app, when it is not running yet"),
			"size":    map[string]any{"type": "string", "enum": []string{"computer", "phone"}},
			"steps": map[string]any{"type": "array", "description": "What to do in the app, in order, before the picture", "items": map[string]any{
				"type": "object", "required": []string{"do"}, "additionalProperties": false, "properties": map[string]any{
					"do":   map[string]any{"type": "string", "enum": []string{"click", "type", "press", "scroll", "hover", "drag", "wait"}},
					"to":   words(dragTo),
					"on":   words("For click, type, hover and drag: the words on the button, link or field, or a CSS selector. For scroll: what to bring into view; empty goes one screen down"),
					"text": words("What to type; the key to press (Enter, Tab, Escape); or the seconds to wait"),
				}}},
		}}, p.look)
}

func (p *Project) look(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Address, Start, Size string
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
	browser := findBrowser()
	if browser == "" {
		return refuse("Not seen: there is no Chrome, Chromium, Edge or Brave on this computer, and Mr. Code looks through one of them. Tell the owner that nobody has seen the app on a screen.")
	}
	address, where := a.Address, ""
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
		address, where = served+(&url.URL{Path: "/" + rel}).EscapedPath(), OwnPages+" · "+rel
	}
	detail := where
	if a.Size == "phone" {
		detail += "\nAt phone size"
	}
	for _, step := range a.Steps {
		detail += "\n- " + step.String()
	}
	ok, err := p.ApproveCommand(ctx, LookAction, detail)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return refuse("The owner said no to opening the app. Nobody has seen it on a screen.")
	}

	if strings.TrimSpace(a.Start) != "" {
		if answers(ctx, address) {
			return refuse("Something already answers at " + a.Address + ". If that is this app, look again without start; if it is another program, start the app on a free port.")
		}
		before, _ := p.FileSums(ctx)
		running, stop := context.WithCancel(context.WithValue(context.WithValue(ctx, networkKey{}, true), waitsKey{}, true))
		// The command asks the owner first; the wait counts from its start.
		begun := make(chan struct{})
		running = context.WithValue(running, begunKey{}, func() { close(begun) })
		done := make(chan struct{})
		var said agent.ToolResult
		var failed error
		go func() {
			defer close(done)
			said, failed = p.RunCommand(running, p.PlainCommand(a.Start), 0)
		}()
		finish := func() { stop(); <-done }
		defer finish()
		var late <-chan time.Time
		for up := false; !up; {
			select {
			case <-done:
				if ctx.Err() != nil {
					return agent.ToolResult{}, ctx.Err()
				}
				if said.Content == "" && failed != nil {
					return said, failed
				}
				return refuse("The app did not stay up, so there was nothing to see. What its command said:\n" + said.Content)
			case <-begun:
				begun, late = nil, time.After(lookStart)
			case <-late:
				finish()
				return refuse(fmt.Sprintf("The app started, but nothing answered at %s within %s. What its command said:\n%s", a.Address, lookStart, said.Content))
			case <-time.After(300 * time.Millisecond):
				up = begun == nil && answers(ctx, address)
			}
		}
		seen, err := p.see(ctx, browser, address, a.Size == "phone", a.Steps)
		finish()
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
	return p.see(ctx, browser, address, a.Size == "phone", a.Steps)
}

func onThisComputer(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
