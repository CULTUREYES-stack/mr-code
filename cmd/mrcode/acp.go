package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Mr. Code inside a code editor, over the Agent Client Protocol, version 1:
// `mrcode acp` reads the editor's lines and gives each chat its own Mr. Code,
// started with --editor. That one speaks through the phone link's own lines,
// so cards, rules, limits and the team are the same everywhere.

// acpLine is one JSON-RPC line, either way.
type acpLine struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpError       `json:"error,omitempty"`
}

type acpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const (
	acpBadParams = -32602
	acpNoMethod  = -32601
	acpInternal  = -32603
	acpNoSession = -32002
)

// noSuchChat is what opening a chat that is not there says.
const noSuchChat = "no matching session for this project"

// acpOut writes whole lines from several chats to one place.
type acpOut struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *acpOut) line(data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = o.w.Write(append(bytes.TrimSpace(data), '\n'))
}

func (o *acpOut) send(l acpLine) {
	l.Version = "2.0"
	if data, err := json.Marshal(l); err == nil {
		o.line(data)
	}
}

func (o *acpOut) result(id json.RawMessage, v any) {
	data, _ := json.Marshal(v)
	o.send(acpLine{ID: id, Result: data})
}

func (o *acpOut) fail(id json.RawMessage, code int, message string) {
	o.send(acpLine{ID: id, Error: &acpError{Code: code, Message: message}})
}

// linesOf hands over every line whole, however long it is.
func linesOf(r io.Reader, do func([]byte)) {
	lines := bufio.NewReader(r)
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			do(line)
		}
		if err != nil {
			return
		}
	}
}

// acpChat is one chat's own Mr. Code, as the editor's side sees it.
type acpChat struct {
	in     io.WriteCloser
	out    io.Reader
	wait   func() string // ends it, and says what it wrote when it failed
	ended  chan struct{}
	mu     sync.Mutex
	asked  map[string]json.RawMessage // the editor's requests with no answer yet
	closed bool
}

type acpServer struct {
	out    *acpOut
	start  func(id, cwd string, load bool) (*acpChat, error)
	mu     sync.Mutex
	chats  map[string]*acpChat
	client json.RawMessage // what the editor said it can do
	made   int
}

// serveACP answers an editor until it closes.
func serveACP(in io.Reader, out io.Writer, start func(id, cwd string, load bool) (*acpChat, error)) {
	s := &acpServer{out: &acpOut{w: out}, start: start, chats: map[string]*acpChat{}, client: json.RawMessage(`{}`)}
	linesOf(in, func(line []byte) {
		var l acpLine
		if json.Unmarshal(line, &l) != nil {
			s.out.fail(json.RawMessage("null"), -32700, "this line is not JSON")
			return
		}
		s.take(l, line)
	})
	s.mu.Lock()
	chats := slices.Collect(maps.Values(s.chats))
	s.mu.Unlock()
	for _, chat := range chats {
		_ = chat.in.Close()
	}
	for _, chat := range chats {
		<-chat.ended
	}
}

func (s *acpServer) chat(id string) *acpChat {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chats[id]
}

func (s *acpServer) take(l acpLine, line []byte) {
	if l.Method == "" { // an answer to one of the chats
		var id string
		if json.Unmarshal(l.ID, &id) == nil {
			session, _, _ := strings.Cut(id, "#")
			if chat := s.chat(session); chat != nil {
				chat.pass(line, nil)
			}
		}
		return
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(l.Params, &p)
	request := len(l.ID) > 0
	switch l.Method {
	case "initialize":
		s.client = l.Params
		s.out.result(l.ID, map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":         true,
				"promptCapabilities":  map[string]any{"image": true, "embeddedContext": true},
				"mcpCapabilities":     map[string]any{"http": true},
				"sessionCapabilities": map[string]any{"close": map[string]any{}},
			},
			"agentInfo":   map[string]any{"name": "mr-code", "title": "Mr. Code", "version": version},
			"authMethods": []any{},
		})
	case "session/new", "session/load":
		load := l.Method == "session/load"
		if info, err := os.Stat(p.Cwd); !filepath.IsAbs(p.Cwd) || err != nil || !info.IsDir() {
			s.out.fail(l.ID, acpBadParams, "cwd must be the full path of a folder that is there")
			return
		}
		id := p.SessionID
		if !load {
			s.made++
			id = fmt.Sprintf("session-%s-%d%d", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid(), s.made)
		} else if !strings.HasPrefix(id, "session-") || filepath.Base(id) != id || strings.Contains(id, "#") {
			s.out.fail(l.ID, acpNoSession, "no such chat")
			return
		}
		if old := s.chat(id); old != nil {
			_ = old.in.Close()
			<-old.ended
		}
		chat, err := s.start(id, p.Cwd, load)
		if err != nil {
			s.out.fail(l.ID, acpInternal, "Mr. Code could not start: "+err.Error())
			return
		}
		chat.asked, chat.ended = map[string]json.RawMessage{}, make(chan struct{})
		s.mu.Lock()
		s.chats[id] = chat
		s.mu.Unlock()
		go s.follow(id, chat)
		first, _ := json.Marshal(acpLine{Version: "2.0", Method: "initialize", Params: s.client})
		chat.pass(first, nil)
		chat.pass(line, l.ID)
	case "session/close":
		if chat := s.chat(p.SessionID); chat != nil {
			_ = chat.in.Close()
			<-chat.ended
		}
		s.out.result(l.ID, map[string]any{})
	case "session/prompt", "session/cancel":
		chat := s.chat(p.SessionID)
		if chat != nil && chat.pass(line, l.ID) {
			return
		}
		if request {
			s.out.fail(l.ID, acpNoSession, "this chat is not open")
		}
	default:
		if request {
			s.out.fail(l.ID, acpNoMethod, "Mr. Code has no "+l.Method)
		}
	}
}

// pass gives a chat one line; id is the request it owes an answer.
func (c *acpChat) pass(line []byte, id json.RawMessage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if len(id) > 0 {
		c.asked[string(id)] = id
	}
	_, err := c.in.Write(append(slices.Clone(line), '\n'))
	return err == nil || len(id) > 0 // follow answers what it still owes
}

// follow passes a chat's lines on, and answers what it left open when it ends.
func (s *acpServer) follow(id string, chat *acpChat) {
	linesOf(chat.out, func(line []byte) {
		var l acpLine
		if json.Unmarshal(line, &l) != nil {
			return // not a line for the editor
		}
		if l.Method == "" {
			chat.mu.Lock()
			delete(chat.asked, string(l.ID))
			chat.mu.Unlock()
		}
		s.out.line(line)
	})
	why := chat.wait()
	chat.mu.Lock()
	chat.closed = true
	for _, open := range chat.asked {
		code := acpInternal
		if strings.Contains(why, noSuchChat) {
			code = acpNoSession
		}
		s.out.fail(open, code, strings.TrimSpace("Mr. Code closed this chat. "+why))
	}
	chat.mu.Unlock()
	s.mu.Lock()
	if s.chats[id] == chat {
		delete(s.chats, id)
	}
	s.mu.Unlock()
	close(chat.ended)
}

// startACPChat starts this same program for one chat.
func startACPChat(id, cwd string, load bool) (*acpChat, error) {
	args := []string{"-C", cwd, "--editor=" + id}
	if load {
		args = append(args, "-c")
	}
	args = append(args, launchFlags(os.Args[1:])...)
	cmd := exec.Command(startedAs, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	said := &endOf{}
	cmd.Stderr = io.MultiWriter(os.Stderr, said)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &acpChat{in: in, out: out, wait: func() string {
		// Its lines ended, so it is closing; one that hangs is not waited for.
		hung := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
		defer hung.Stop()
		if cmd.Wait() == nil {
			return ""
		}
		return said.String()
	}}, nil
}

// endOf keeps the last of what a program wrote.
type endOf struct {
	mu   sync.Mutex
	data []byte
}

func (e *endOf) Write(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.data = append(e.data, p...)
	e.data = e.data[max(0, len(e.data)-1<<10):]
	return len(p), nil
}

func (e *endOf) String() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(e.data), ""))
}

// editorLink stands between one chat and its editor: the phone link's lines
// on one side, the protocol's on the other.
type editorLink struct {
	out     *acpOut
	session string
	load    bool
	joined  bool // the chat this link was started for is open

	mu       sync.Mutex
	model    io.WriteCloser
	over     bool
	opening  json.RawMessage // the request to open the chat, until it is
	servers  json.RawMessage // the editor's own MCP servers, until it is open
	sent     int64           // messages and answers given to the chat
	turn     []json.RawMessage
	stopping bool
	ask      *remoteAsk
	askShown bool
	open     bool // the editor was told the chat is open
	commands []map[string]string
	asked    bool // the owner wrote here; no card is shown before
	starting bool // the editor's servers are connecting
	asks     int
	allowing map[string]string // a permission asked of the editor: the card's id
	lone     map[string]bool   // cards shown as a step of their own
	shown    map[string]remoteBlock
	parts    map[string]int
	plan     string
	usage    string
}

// editor is this process's link, when it was started for an editor's chat, and
// carriedName the name its first chat is saved under.
var (
	editor      *editorLink
	carriedName string
)

func newEditorLink(session string, load bool, out io.Writer) *editorLink {
	return &editorLink{out: &acpOut{w: out}, session: session, load: load, allowing: map[string]string{}, lone: map[string]bool{}, shown: map[string]remoteBlock{}, parts: map[string]int{}}
}

// join gives a chat its end of the link. A project opened from the chat joins
// the same link again.
func (e *editorLink) join() net.Conn {
	chat, own := net.Pipe()
	e.mu.Lock()
	e.model, e.ask = own, nil
	over := e.over
	e.mu.Unlock()
	if over {
		_ = own.Close()
	}
	go linesOf(own, e.fromChat)
	return chat
}

// read takes the editor's lines until it closes, which ends the chat.
func (e *editorLink) read(in io.Reader) {
	linesOf(in, func(line []byte) {
		var l acpLine
		if json.Unmarshal(line, &l) == nil {
			e.fromEditor(l)
		}
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	e.over = true
	for _, id := range e.turn {
		e.out.result(id, map[string]any{"stopReason": "cancelled"})
	}
	e.turn = nil
	if e.model != nil {
		_ = e.model.Close()
	}
}

func (e *editorLink) tell(v any) {
	data, err := json.Marshal(v)
	if err != nil || e.model == nil {
		return
	}
	// The chat may be writing to us at this moment: never wait for it here.
	model := e.model
	e.queue(func() { _, _ = model.Write(append(data, '\n')) })
}

// queue keeps what is written to the chat in order, off this goroutine.
var editorQueue = make(chan func(), 1024)
var editorQueueOnce sync.Once

func (e *editorLink) queue(do func()) {
	editorQueueOnce.Do(func() {
		go func() {
			for do := range editorQueue {
				do()
			}
		}()
	})
	editorQueue <- do
}

func (e *editorLink) update(v map[string]any) {
	params, _ := json.Marshal(map[string]any{"sessionId": e.session, "update": v})
	e.out.send(acpLine{Method: "session/update", Params: params})
}

func (e *editorLink) says(text string) {
	e.asks++
	e.chunk("agent_message_chunk", "card-"+strconv.Itoa(e.asks), text)
}

func (e *editorLink) chunk(kind, id, text string) {
	if text != "" {
		e.update(map[string]any{"sessionUpdate": kind, "messageId": id, "content": map[string]any{"type": "text", "text": text}})
	}
}

func (e *editorLink) fromEditor(l acpLine) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch l.Method {
	case "session/new", "session/load":
		var p struct {
			Servers json.RawMessage `json:"mcpServers"`
		}
		_ = json.Unmarshal(l.Params, &p)
		e.opening, e.servers = l.ID, p.Servers
		e.opened()
	case "session/prompt":
		e.prompt(l)
	case "session/cancel":
		e.stopping = len(e.turn) > 0
		e.tell(map[string]any{"type": "stop"})
	case "":
		var id string
		_ = json.Unmarshal(l.ID, &id)
		card, ok := e.allowing[id]
		if !ok {
			return
		}
		delete(e.allowing, id)
		var r struct {
			Outcome struct {
				Outcome string `json:"outcome"`
				Option  string `json:"optionId"`
			} `json:"outcome"`
		}
		_ = json.Unmarshal(l.Result, &r)
		// Only an answer that was offered counts; anything else is a no.
		value, state := "decline", "failed"
		if r.Outcome.Outcome == "selected" && slices.Contains([]string{"allow", "session", "always"}, r.Outcome.Option) {
			value, state = r.Outcome.Option, "completed"
		}
		if e.lone[card] {
			delete(e.lone, card)
			e.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": card, "status": state})
		}
		e.answer(card, value, "")
	}
}

func (e *editorLink) answer(id, value, text string) {
	e.sent++
	e.askShown = false
	e.tell(map[string]any{"type": "answer", "id": id, "value": value, "text": text, "n": e.sent})
}

// cardNumber is an answer to a numbered card: the number alone, or the number,
// a colon and words that go with it. A message that only begins with a number
// is a message.
var cardNumber = regexp.MustCompile(`(?s)^\s*(\d{1,3})\s*(?::\s*(.*))?$`)

func (e *editorLink) prompt(l acpLine) {
	text, images, err := promptParts(l.Params)
	if err == nil && text == "" && len(images) == 0 {
		err = errors.New("the message is empty")
	}
	if err != nil {
		e.out.fail(l.ID, acpBadParams, err.Error())
		return
	}
	e.turn, e.stopping, e.asked = append(e.turn, l.ID), false, true
	if ask := e.ask; ask != nil && e.askShown && len(images) == 0 {
		number, words := -1, ""
		if m := cardNumber.FindStringSubmatch(text); m != nil {
			number, _ = strconv.Atoi(m[1])
			words = strings.TrimSpace(m[2])
		}
		switch ask.Kind {
		case "question":
			if name, _, _ := strings.Cut(strings.TrimPrefix(text, "/"), " "); strings.HasPrefix(text, "/") && slices.ContainsFunc(slashCommands, func(c slashCommand) bool { return c.Name == name }) {
				e.answer(ask.ID, "key:esc", "") // a command, not an answer
				break
			}
			if number >= 1 && number <= len(ask.Options) {
				text = strings.TrimSpace(ask.Options[number-1].Value + " " + words)
			}
			e.answer(ask.ID, "", text)
			return
		case "approve":
			value := "decline" // other words say what to do instead
			if number >= 1 && number <= len(ask.Options) {
				value, text = ask.Options[number-1].Value, words
			}
			e.answer(ask.ID, value, text)
			return
		case "plan":
			if number >= 1 && number <= len(ask.Rows) {
				e.answer(ask.ID, "pick:"+strconv.Itoa(number-1), words)
				return
			}
			// Other words leave the card and are a message, as when typed.
		case "menu", "picker":
			switch {
			case number == 0:
				e.answer(ask.ID, "key:esc", "")
				return
			case number > 0 && number <= len(ask.Rows):
				e.answer(ask.ID, "pick:"+strconv.Itoa(number-1), "")
				return
			case ask.Field != nil && !strings.HasPrefix(text, "/"):
				e.answer(ask.ID, "text:"+text, "")
				return
			}
			e.answer(ask.ID, "key:esc", "")
		case "side":
			if number == 0 {
				e.answer(ask.ID, "key:esc", "")
			} else {
				e.answer(ask.ID, "text:"+text, "")
			}
			return
		}
	}
	e.sent++
	message := map[string]any{"type": "message", "text": text, "n": e.sent}
	if len(images) > 0 {
		message["images"] = images
	}
	e.tell(message)
}

// promptParts reads a message: its words, the files it names or carries, and
// its pictures.
func promptParts(params json.RawMessage) (string, []string, error) {
	var p struct {
		Prompt []struct {
			Type, Text, Data, URI, Name string
			Resource                    struct {
				URI, Text string
				Blob      string
			}
		} `json:"prompt"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return "", nil, errors.New("the message could not be read: " + err.Error())
	}
	var text strings.Builder
	var after []string
	var images []string
	for _, part := range p.Prompt {
		switch part.Type {
		case "text":
			text.WriteString(part.Text)
		case "resource_link":
			text.WriteString(filePath(cmp.Or(part.URI, part.Name)))
		case "resource":
			if part.Resource.Blob != "" {
				return "", nil, errors.New("a file that is not text cannot be sent this way: name its path")
			}
			path := filePath(part.Resource.URI)
			text.WriteString(path)
			after = append(after, "From "+path+":\n````\n"+part.Resource.Text+"\n````")
		case "image":
			if _, err := base64.StdEncoding.DecodeString(part.Data); err != nil || part.Data == "" {
				return "", nil, errors.New("the picture could not be read")
			}
			images = append(images, part.Data)
		default:
			return "", nil, fmt.Errorf("Mr. Code cannot take %q", part.Type)
		}
	}
	return strings.TrimSpace(strings.Join(append([]string{text.String()}, after...), "\n\n")), images, nil
}

// filePath is the path a file:// address names, or the address itself.
func filePath(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "file" {
		return address
	}
	path := u.Path
	if len(path) > 2 && path[0] == '/' && path[2] == ':' { // /C:/folder on Windows
		path = path[1:]
	}
	if u.Fragment != "" {
		path += "#" + u.Fragment
	}
	return path
}

// serversWait is how long opening a chat waits for the editor's own servers; a
// slower one is there from a later message on.
const serversWait = 10 * time.Second

// opened answers the request to open the chat, once the chat is there, the
// request has come and the servers in it had their time.
func (e *editorLink) opened() {
	if e.opening == nil || !e.joined {
		return
	}
	if len(e.servers) > 2 {
		e.sent++
		e.tell(map[string]any{"type": "servers", "servers": e.servers, "n": e.sent})
		e.servers, e.starting = nil, true
		time.AfterFunc(serversWait, func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.starting = false
			e.opened()
		})
	}
	if e.starting {
		return
	}
	if e.load {
		e.out.result(e.opening, map[string]any{})
	} else {
		e.out.result(e.opening, map[string]any{"sessionId": e.session})
	}
	e.opening, e.open = nil, true
	e.asked = e.asked || e.load // what waits in a reopened chat is shown at once
	e.tellCommands()
}

func (e *editorLink) tellCommands() {
	e.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": append([]map[string]string{}, e.commands...)})
}

// notInEditor are the commands about the terminal itself.
var notInEditor = toolSet("/remote-control", "/restart", "/quit", "/exit", "/mouse", "/theme", "/tab", "/vim", "/footer", "/copy")

func (e *editorLink) fromChat(line []byte) {
	var kind struct {
		Type     string              `json:"type"`
		Commands []map[string]string `json:"commands"`
		Blocks   []remoteBlock       `json:"blocks"`
	}
	if json.Unmarshal(line, &kind) != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch kind.Type {
	case "hello":
		e.commands = nil
		for _, c := range kind.Commands {
			if !notInEditor[c["name"]] {
				e.commands = append(e.commands, map[string]string{"name": strings.TrimPrefix(c["name"], "/"), "description": c["description"]})
			}
		}
		if e.open {
			e.tellCommands() // another project was opened from the chat
		}
	case "ask":
		var ask remoteAsk
		if json.Unmarshal(line, &ask) != nil {
			return
		}
		if e.ask == nil || e.ask.ID != ask.ID {
			e.askShown = false
		}
		e.ask = &ask // shown at the status that follows it
	case "blocks":
		e.blocks(kind.Blocks)
	case "status":
		var st remoteStatus
		if json.Unmarshal(line, &st) == nil {
			e.status(st)
		}
	}
}

// status comes after everything the chat showed before it: here a turn ends.
func (e *editorLink) status(st remoteStatus) {
	if e.starting = e.starting && (st.Starting || st.Took < e.sent); !e.joined || !e.starting {
		e.joined = true
		e.opened()
	}
	if plan, _ := json.Marshal(st.Steps); string(plan) != e.plan && (e.plan != "" || len(st.Steps) > 0) {
		e.plan = string(plan)
		e.update(map[string]any{"sessionUpdate": "plan", "entries": append([]remoteStep{}, st.Steps...)})
	}
	if st.Size > 0 {
		usage := map[string]any{"sessionUpdate": "usage_update", "used": st.Used, "size": st.Size}
		if st.Spent > 0 {
			usage["cost"] = map[string]any{"amount": st.Spent, "currency": "USD"}
		}
		if now := fmt.Sprint(usage); now != e.usage {
			e.usage = now
			e.update(usage)
		}
	}
	if st.Took < e.sent {
		return // the last message has not reached the chat yet
	}
	if e.ask != nil && e.ask.ID != st.Card {
		e.ask = nil // answered, or closed by itself
	}
	if e.ask != nil && !e.askShown && e.asked {
		e.askShown = true
		if isStep(*e.ask) {
			e.permission(*e.ask)
		} else {
			e.show(*e.ask)
		}
	}
	// A card to answer by message ends the turn: the next message answers it. A
	// plan can wait on its card while a message is answered.
	if approving := e.ask != nil && isStep(*e.ask); approving || st.Busy && (e.ask == nil || e.ask.Kind == "plan") {
		return
	}
	reason := "end_turn"
	if e.stopping {
		reason = "cancelled"
	}
	for _, id := range e.turn {
		e.out.result(id, map[string]any{"stopReason": reason})
	}
	e.turn, e.stopping = nil, false
}

// isStep reports a question the owner may allow for good. Only these go to the
// editor as a permission, because it may answer them by itself. What has to be
// asked each time (a deletion, a push, work without a design) is written out,
// and the owner's own message answers it.
func isStep(ask remoteAsk) bool {
	return ask.Kind == "approve" && !ask.Irreversible && slices.ContainsFunc(ask.Options, func(o remoteOption) bool { return o.Value == "session" || o.Value == "always" })
}

// permission asks the editor about one step.
func (e *editorLink) permission(ask remoteAsk) {
	kinds := map[string]string{"allow": "allow_once", "session": "allow_always", "always": "allow_always", "decline": "reject_once"}
	var options []map[string]string
	for _, o := range ask.Options {
		if kind := kinds[o.Value]; kind != "" {
			options = append(options, map[string]string{"optionId": o.Value, "name": o.Label, "kind": kind})
		}
	}
	// The question belongs to the step that waits for it, when it is plain
	// which one that is.
	step, running := ask.ID, 0
	for id, b := range e.shown {
		if b.Kind == "tool" && b.ToolState == "Running" && b.Tool != "thinking" {
			step = id
			running++
		}
	}
	if running != 1 {
		step = ask.ID
		e.lone[step] = true
		e.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": step, "title": ask.Title, "kind": acpKind(ask.Tool), "status": "pending"})
	}
	e.asks++
	id := e.session + "#" + strconv.Itoa(e.asks)
	e.allowing[id] = ask.ID
	params, _ := json.Marshal(map[string]any{"sessionId": e.session, "options": options, "toolCall": map[string]any{
		"toolCallId": step, "title": ask.Title, "kind": acpKind(ask.Tool), "status": "pending", "content": acpText(askText(ask)),
	}})
	raw, _ := json.Marshal(id)
	e.out.send(acpLine{ID: raw, Method: "session/request_permission", Params: params})
}

// askText is what an approval card says.
func askText(ask remoteAsk) string {
	var text []string
	for _, line := range ask.Body {
		text = append(text, line.Text)
	}
	text = append(append(text, ask.Where...), ask.Question)
	if ask.Irreversible {
		text = append(text, "This cannot be undone.")
	}
	return strings.Join(text, "\n")
}

func acpText(text string) []any {
	return []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
}

// acpKind is the editor's icon for a step.
func acpKind(tool string) string {
	tool = strings.ToLower(tool)
	for _, k := range []struct{ kind, words string }{
		{"think", "thinking"}, {"fetch", "web|fetch|http"}, {"search", "search|find|grep|glob"}, {"delete", "delete|remove"}, {"move", "move|rename"},
		{"edit", "edit|write|patch|replace"}, {"execute", "command|shell|run|check|bash"}, {"read", "read|list|open|look"},
	} {
		for _, word := range strings.Split(k.words, "|") {
			if strings.Contains(tool, word) {
				return k.kind
			}
		}
	}
	return "other"
}

// show writes a card into the chat, with a number before each choice. The next
// message answers it.
func (e *editorLink) show(ask remoteAsk) {
	text := []string{"**" + ask.Title + "**"}
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			text = append(text, s)
		}
	}
	number := func(i int, label, detail string) string {
		if detail != "" {
			detail = " · " + strings.ReplaceAll(detail, "\n", " ")
		}
		return strconv.Itoa(i+1) + ". " + label + detail
	}
	var choices []string
	switch ask.Kind {
	case "secret", "connect":
		// A key is never typed into an editor's chat, where it would be kept.
		if ask.Kind == "secret" {
			add(ask.Prompt)
			add("A key is not given here: the editor would keep it in the chat. Open a terminal in this folder, run mrcode, and give it when he asks.")
		} else {
			add("No model is connected yet. Open a terminal, run mrcode, and use /connect. Then send your message again.")
		}
		e.says(strings.Join(text, "\n\n"))
		if ask.Kind == "secret" {
			e.tell(map[string]any{"type": "leave"})
		} else {
			e.answer(ask.ID, "key:esc", "")
		}
		e.ask = nil
		return
	case "approve":
		add(askText(ask))
		for i, o := range ask.Options {
			choices = append(choices, number(i, o.Label, ""))
		}
	case "question":
		add(ask.Question)
		for i, o := range ask.Options {
			choices = append(choices, number(i, o.Label, ""))
		}
	case "plan":
		add(ask.Text)
		add(ask.Question)
		for i, row := range ask.Rows {
			choices = append(choices, number(i, row.Label, ""))
		}
	case "info":
		if ask.Text != "" {
			add("````\n" + strings.Trim(ask.Text, "\n") + "\n````")
		}
		e.says(strings.Join(text, "\n\n"))
		e.answer(ask.ID, "key:esc", "")
		e.ask = nil
		return
	default:
		add(ask.Text)
		add(ask.Prompt)
		group := ""
		for i, row := range ask.Rows {
			if row.Group != group {
				group = row.Group
				choices = append(choices, "\n"+group)
			}
			choices = append(choices, number(i, row.Label, row.Detail))
		}
		choices = append(choices, "0. Close")
	}
	add(strings.Join(choices, "\n"))
	switch {
	case ask.Kind == "question" && len(choices) == 0:
	case ask.Kind == "question":
		add("Answer with a number, or in your own words.")
	case ask.Kind == "approve":
		add("Answer with a number. Any other words are a no, and tell Mr. Code what to do instead.")
	case ask.Kind == "plan":
		add("Answer with a number. To add words, write them after it: 1: your words. Any other message is a message to Mr. Code, and the plan waits; /plan review shows it again.")
	case ask.Kind == "side":
	case ask.Field != nil:
		add("Answer with a number, or write words to search.")
	default:
		add("Answer with a number.")
	}
	e.says(strings.Join(text, "\n\n"))
}

// blocks sends what is new in the chat since the last time.
func (e *editorLink) blocks(list []remoteBlock) {
	replay := e.load && !e.joined
	from := 0
	if _, known := e.shown[firstID(list)]; !known && len(e.shown) > 0 {
		// Another chat, or this one drawn anew: what it already said is not
		// said again, only what came after its last message.
		for i, b := range list {
			if b.Kind == "user" || b.Kind == "assistant" {
				from = i + 1
			}
		}
	}
	for i, b := range list {
		if b.ID == "" {
			continue
		}
		was, known := e.shown[b.ID]
		if i < from {
			e.shown[b.ID] = b
			continue
		}
		if known && was.Body == b.Body && was.ToolState == b.ToolState && was.Title == b.Title && was.Streaming == b.Streaming {
			continue
		}
		thinking := b.Kind == "tool" && b.Tool == "thinking"
		switch {
		case b.Kind == "user":
			if replay {
				e.chunk("user_message_chunk", b.ID, b.Body)
			}
		case b.Kind == "assistant" || thinking:
			kind := "agent_message_chunk"
			if thinking {
				kind = "agent_thought_chunk"
			}
			fresh, more := strings.CutPrefix(b.Body, was.Body)
			switch {
			case more:
			case strings.HasPrefix(was.Body, b.Body):
				b.Body, fresh = was.Body, ""
			case b.Streaming:
				b.Body, fresh = was.Body, "" // the end says how it reads
			default:
				e.parts[b.ID]++
				fresh = b.Body
			}
			id := b.ID
			if n := e.parts[b.ID]; n > 0 {
				id += "-" + strconv.Itoa(n)
			}
			e.chunk(kind, id, fresh)
		case b.Kind == "tool":
			states := map[string]string{"Running": "in_progress", "Failed": "failed", "Interrupted": "failed"}
			step := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": b.ID, "title": b.Title, "status": cmp.Or(states[b.ToolState], "completed")}
			if !known {
				step["sessionUpdate"], step["kind"] = "tool_call", acpKind(b.Tool)
				if b.Tool != "" {
					step["name"] = b.Tool
				}
			}
			if text := strings.TrimSpace(cmp.Or(b.Body, b.Detail)); text != "" {
				step["content"] = acpText(text)
			}
			e.update(step)
		case b.Title == answeredFrom("editor"):
			// The editor shows the answer itself.
		default:
			e.chunk("agent_message_chunk", b.ID, strings.TrimSpace("**"+b.Title+"**\n\n"+b.Body))
		}
		e.shown[b.ID] = b
	}
}

func firstID(list []remoteBlock) string {
	if len(list) == 0 {
		return ""
	}
	return list[0].ID
}

// editorServers connects the MCP servers the editor gave for this chat. They
// are not kept: the next chat gets its own.
func (m *model) editorServers(raw json.RawMessage) tea.Cmd {
	type pair struct{ Name, Value string }
	var servers []struct {
		Type, Name, Command, URL string
		Args                     []string
		Env, Headers             []pair
	}
	if err := json.Unmarshal(raw, &servers); err != nil {
		m.mcpNotice("MCP servers", "The editor's servers could not be read: "+err.Error())
		return nil
	}
	values := func(pairs []pair) map[string]string {
		out := map[string]string{}
		for _, p := range pairs {
			out[p.Name] = p.Value
		}
		return out
	}
	var starts []tea.Cmd
	for _, s := range servers {
		name := strings.Trim(notAlias.ReplaceAllString(strings.ToLower(s.Name), "-"), "-_0123456789")
		if name = name[:min(len(name), 48)]; !mcpAlias.MatchString(name) {
			name = "editor-server"
		}
		if _, there := m.mcpClients[name]; there {
			continue
		}
		profile := mcpProfile{URL: s.URL, Headers: values(s.Headers)}
		if s.Command != "" {
			profile = mcpProfile{Command: append([]string{s.Command}, s.Args...), Env: values(s.Env)}
		}
		m.mcpPending++
		starts = append(starts, func() tea.Msg {
			result := m.connectMCP(name, profile)
			result.quiet, result.guest = true, true
			return result
		})
	}
	return tea.Batch(starts...)
}

var notAlias = regexp.MustCompile(`[^a-z0-9_-]+`)

// editorOptions run the chat with no screen: the editor draws it.
func editorOptions(ctx context.Context) []tea.ProgramOption {
	return []tea.ProgramOption{tea.WithContext(ctx), tea.WithInput(nil), tea.WithoutRenderer(), tea.WithOutput(io.Discard)}
}
