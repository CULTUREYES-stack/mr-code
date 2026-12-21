package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
)

// The bridge between a running Mr. Code session and the nod companion daemon
// (~/agent-phone). Everything here is off until the owner types
// /remote-control: no socket is dialed, no goroutine runs, nothing is written.
//
// Over <state dir>/nod.sock (newline-delimited JSON) the bridge sends hello,
// ensure-link, ask, ask_closed, already_answered, blocks, status and unlink;
// the daemon sends link, answer, message and unlinked back.
const (
	remoteVersion     = "0.1.0"
	remoteLocalAddr   = "http://127.0.0.1:8790"
	remoteDefaultPort = 8790
	remoteMaxBlocks   = 200
	remoteMaxBody     = 8 << 10
	remoteLinkWait    = 5 * time.Second
	remoteDialStep    = 100 * time.Millisecond
	remoteDialWait    = 10 * time.Second
)

// remoteLine is one JSON line from the daemon.
type remoteLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Value     string `json:"value"`
	Text      string `json:"text"`
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
	Paired    bool   `json:"paired"`
	Mode      string `json:"mode"`
	Reason    string `json:"reason"`
	Error     string `json:"error"`
}

// remoteLink is the daemon's reply to ensure-link. Mode is how the internet
// link stands: "ready" (url is the https address the phone opens),
// "missing" (Tailscale is not installed and none was ever saved) or
// "funnel_failed" (Tailscale is installed but Funnel is off or failed;
// Reason is the one plain line Tailscale gave).
type remoteLink struct {
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
	Paired    bool   `json:"paired"`
	Mode      string `json:"mode"`
	Reason    string `json:"reason"`
	Error     string `json:"error"`
}

// remoteAnswerMsg is a phone's tap on an approval or question card: the
// card's id, the value chosen (allow, session, always, decline for an
// approval; an option's text or index for a question), and the words typed
// for a question.
type remoteAnswerMsg struct {
	id    string
	value string
	text  string
}

// remoteMessageMsg is a chat message typed on the phone.
type remoteMessageMsg struct{ text string }

// remoteLinkMsg carries the daemon's link reply to the Update loop.
type remoteLinkMsg struct {
	link remoteLink
	err  error
}

// remoteClosedMsg says the daemon closed the socket while it was in use.
type remoteClosedMsg struct{ r *remote }

// remoteUnlinkedMsg says the daemon forgot the paired phone.
type remoteUnlinkedMsg struct{}

// remoteOption is one choice sent to the phone, with the terminal's own label.
type remoteOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// remoteCardLine is one cleaned body line of an approval card: the kind the
// terminal colours it by ("command", "path", "add", "del", "hunk" or
// "text") and the text already carrying its prefix ($, ✎, +, -, @@).
type remoteCardLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// remoteAsk is the ask line mirrored from a pending approvalMsg. Every piece
// of an approval card comes from approvalCard: the title, the plain tag, the
// cleaned body lines, the where line, the question, all the options in the
// terminal's order with the terminal's labels and values, and the
// highlighted value. A secret carries only its name and its why text; never
// its value.
type remoteAsk struct {
	Type         string           `json:"type"`
	ID           string           `json:"id"`
	Kind         string           `json:"kind"`
	Title        string           `json:"title"`
	Question     string           `json:"question"`
	Prompt       string           `json:"prompt"`
	Body         []remoteCardLine `json:"body,omitempty"`
	Where        []string         `json:"where,omitempty"`
	Secret       string           `json:"secret,omitempty"`
	Options      []remoteOption   `json:"options"`
	Highlighted  string           `json:"highlighted"`
	Irreversible bool             `json:"irreversible"`
	Scope        string           `json:"scope"`
	Tag          string           `json:"tag"`
	Tool         string           `json:"tool"`
}

// remoteBlock is one transcript block in the phone's mirror.
type remoteBlock struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ToolState string `json:"toolState"`
	Streaming bool   `json:"streaming"`
}

type remoteBlocks struct {
	Type   string        `json:"type"`
	Blocks []remoteBlock `json:"blocks"`
}

type remoteTask struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	Total int    `json:"total"`
}

type remoteStatus struct {
	Type   string     `json:"type"`
	Busy   bool       `json:"busy"`
	Status string     `json:"status"`
	Task   remoteTask `json:"task"`
	Board  string     `json:"board"`
}

// remote is this session's link to the daemon. m.remote is nil until the
// screen starts (setProgram); conn is nil until /remote-control turns it on.
type remote struct {
	m     *model
	p     *tea.Program
	onMsg func(tea.Msg) // tests: where lines go when no tea.Program is attached

	mu    sync.Mutex
	conn  net.Conn
	token string
	wmu   sync.Mutex

	linkCh chan remoteLink

	// Touched only from Update (and the goroutine waiting on linkCh).
	askFor          *approvalMsg
	askID           string
	askOptions      []remoteOption
	lastFingerprint uint64
	mirrored        bool
	expectUnlinked  bool
}

// setProgram keeps the screen handle so a phone answer or message can reach
// the running program. Called once, right after tea.NewProgram.
func (m *model) setProgram(p *tea.Program) {
	if m.remote == nil {
		m.remote = &remote{m: m, linkCh: make(chan remoteLink, 1)}
	}
	m.remote.p = p
}

// connected reports whether the socket is open.
func (r *remote) connected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn != nil
}

// sendJSON writes one NDJSON line to the daemon; a closed socket is ignored
// here (the reader notices the drop and tells Update).
func (r *remote) sendJSON(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	data = append(data, '\n')
	r.mu.Lock()
	c := r.conn
	r.mu.Unlock()
	if c == nil {
		return
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.Write(data)
}

// close drops the socket (if any) and forgets what was mirrored. The daemon
// clears the session and pending asks when the bridge drops.
func (r *remote) close() {
	r.mu.Lock()
	c := r.conn
	r.conn = nil
	r.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
	r.askFor, r.askID, r.askOptions = nil, "", nil
	r.mirrored, r.lastFingerprint = false, 0
}

// deliver hands a line to the Update loop.
func (r *remote) deliver(msg tea.Msg) {
	if r.p != nil {
		r.p.Send(msg)
		return
	}
	if r.onMsg != nil {
		r.onMsg(msg)
	}
}

// readLoop reads NDJSON lines from the daemon until the socket closes.
func (r *remote) readLoop(c net.Conn) {
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var l remoteLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		switch l.Type {
		case "link":
			select {
			case r.linkCh <- remoteLink{URL: l.URL, Code: l.Code, ExpiresIn: l.ExpiresIn, Paired: l.Paired, Mode: l.Mode, Reason: l.Reason, Error: l.Error}:
			default:
			}
		case "answer":
			r.deliver(remoteAnswerMsg{id: l.ID, value: l.Value, text: l.Text})
		case "message":
			r.deliver(remoteMessageMsg{text: l.Text})
		case "unlinked":
			r.deliver(remoteUnlinkedMsg{})
		}
	}
	r.mu.Lock()
	wasActive := r.conn == c
	if wasActive {
		r.conn = nil
	}
	r.mu.Unlock()
	if wasActive {
		r.deliver(remoteClosedMsg{r: r})
	}
}

// remoteAfterUpdate runs at the end of every Update. When Nod was never
// turned on (no connection) it returns at once: no goroutines, no files, no
// writes. Once connected, it mirrors the pending card and a light snapshot
// of the transcript and status when they change.
func (m *model) remoteAfterUpdate() {
	r := m.remote
	if r == nil || !r.connected() {
		return
	}
	if r.askFor != m.pending {
		if r.askFor != nil && r.askID != "" {
			r.sendJSON(map[string]any{"type": "ask_closed", "id": r.askID, "why": "terminal"})
		}
		r.askFor, r.askID, r.askOptions = nil, "", nil
		if m.pending != nil {
			r.askFor = m.pending
			r.askID = remoteNewID()
			ask := m.remoteAsk(r.askID, m.pending)
			r.askOptions = ask.Options
			r.sendJSON(ask)
		}
	}
	fp := m.remoteFingerprint()
	if r.mirrored && fp == r.lastFingerprint {
		return
	}
	r.lastFingerprint, r.mirrored = fp, true
	r.sendJSON(m.remoteBlocksPayload())
	r.sendJSON(m.remoteStatus())
}

// remoteNewID names a mirrored card so the phone's answer can be matched.
func remoteNewID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("ask-%d", time.Now().UnixNano())
	}
	return "ask-" + hex.EncodeToString(buf)
}

// remoteAsk builds the ask line for a pending card. An approval card is the
// terminal card's own pieces from approvalCard (cleaned body, where line,
// every option in the terminal's order, plain tag, highlighted value), so the
// phone and the terminal can never drift apart. A question carries its
// prompt and options; a secret carries its key name and why text only, and
// never an answer channel.
func (m *model) remoteAsk(id string, a *approvalMsg) remoteAsk {
	ask := remoteAsk{
		Type:         "ask",
		ID:           id,
		Prompt:       ansi.Strip(a.prompt),
		Irreversible: a.irreversible,
		Scope:        a.scope,
		Tool:         a.tool,
		Options:      []remoteOption{},
	}
	switch {
	case a.reply != nil && a.secret != "":
		ask.Kind = "secret"
		ask.Secret = a.secret
		ask.Title = "A key is needed · " + a.secret
	case a.reply != nil:
		ask.Kind = "question"
		ask.Title = "Mr. Code asks"
		ask.Question = ansi.Strip(a.prompt)
		for _, o := range a.options {
			ask.Options = append(ask.Options, remoteOption{Label: o, Value: o})
		}
		if len(a.options) > 0 {
			ask.Highlighted = a.ownerAnswer("")
		}
	default:
		ask.Kind = "approve"
		d := m.approvalCard(a, 100)
		ask.Title = d.Title
		ask.Tag = d.Tag
		ask.Question = d.Question
		for _, line := range d.Body {
			ask.Body = append(ask.Body, remoteCardLine{Kind: line.Kind, Text: line.Text})
		}
		ask.Where = append([]string(nil), d.Where...)
		ask.Options = make([]remoteOption, 0, len(d.Options))
		for _, opt := range d.Options {
			ask.Options = append(ask.Options, remoteOption{Label: opt.Label, Value: opt.Value})
		}
		ask.Highlighted = d.Highlighted
	}
	return ask
}

// remoteFingerprint is a cheap hash of everything the phone mirrors: block
// count and shape, the text of the last two blocks, busy, status, the plan's
// task and the open card. Equal fingerprints mean nothing to send.
func (m *model) remoteFingerprint() uint64 {
	h := fnv.New64a()
	write := func(parts ...string) {
		for _, p := range parts {
			h.Write([]byte(p))
			h.Write([]byte{0})
		}
	}
	write(strconv.Itoa(len(m.blocks)), strconv.FormatBool(m.busy), strconv.FormatBool(m.working), ansi.Strip(m.status), strconv.Itoa(m.streamBlock))
	for i, b := range m.blocks {
		write(b.kind, b.title, b.toolState, strconv.Itoa(len(b.body)))
		if i >= len(m.blocks)-2 {
			h.Write([]byte(b.body))
		}
	}
	b := m.board
	if m.blueprintLocked && b.Total > 0 {
		write(b.Summary())
	}
	if m.pending != nil {
		write(fmt.Sprintf("p:%p", m.pending))
	}
	return h.Sum64()
}

// remoteBlocksPayload is the blocks line: the last 200 blocks, ANSI-stripped,
// 8 KB per body, the streaming reply marked.
func (m *model) remoteBlocksPayload() remoteBlocks {
	start := 0
	if len(m.blocks) > remoteMaxBlocks {
		start = len(m.blocks) - remoteMaxBlocks
	}
	blocks := make([]remoteBlock, 0, len(m.blocks)-start)
	for i := start; i < len(m.blocks); i++ {
		b := m.blocks[i]
		blocks = append(blocks, remoteBlock{
			Kind:      b.kind,
			Title:     ansi.Strip(b.title),
			Body:      remoteCapBody(ansi.Strip(b.body)),
			ToolState: b.toolState,
			Streaming: b.kind == "assistant" && m.streamBlock > 0 && i == m.streamBlock-1,
		})
	}
	return remoteBlocks{Type: "blocks", Blocks: blocks}
}

// remoteCapBody keeps a block's body to 8 KB on a rune boundary.
func remoteCapBody(s string) string {
	if len(s) <= remoteMaxBody {
		return s
	}
	cut := remoteMaxBody
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// remoteStatus is the status line: busy, status words, the plan's current
// task and the board summary.
func (m *model) remoteStatus() remoteStatus {
	st := remoteStatus{
		Type:   "status",
		Busy:   m.busy || m.working,
		Status: ansi.Strip(m.status),
		Task:   m.remoteTask(),
	}
	if m.blueprintLocked && m.board.Total > 0 {
		st.Board = ansi.Strip(m.board.Summary())
	}
	return st
}

// remoteTask is the plan's current task: the open one, or the last one when
// the plan is proven.
func (m *model) remoteTask() remoteTask {
	b := m.board
	if !m.blueprintLocked || b.Total == 0 {
		return remoteTask{}
	}
	if b.NextID != "" {
		for i, row := range b.Rows {
			if row.ID == b.NextID {
				return remoteTask{N: i + 1, Title: row.Name, Total: b.Total}
			}
		}
		return remoteTask{N: 1, Title: b.NextName, Total: b.Total}
	}
	checked := b.Total - len(b.Judged)
	if checked > 0 && b.Proven == checked && len(b.Rows) > 0 {
		return remoteTask{N: checked, Title: b.Rows[len(b.Rows)-1].Name, Total: b.Total}
	}
	return remoteTask{}
}

// remoteApplyAnswer handles a phone's answer to the pending card: an
// approval goes into the same answer channel the terminal keys use, a
// question into its reply channel. First answer wins: with no matching
// pending card the daemon is told already_answered. A secret is never
// answerable from the phone.
func (m *model) remoteApplyAnswer(msg remoteAnswerMsg) tea.Cmd {
	r := m.remote
	if r == nil {
		return nil
	}
	refuse := func() tea.Cmd {
		r.sendJSON(map[string]any{"type": "already_answered", "id": msg.id})
		return nil
	}
	if m.pending == nil || r.askID == "" || r.askID != msg.id || r.askFor != m.pending {
		return refuse()
	}
	a := m.pending
	if a.secret != "" || a.answer == nil && a.reply == nil {
		return refuse()
	}
	if a.reply != nil {
		// A question: the typed words, an option's number or its text.
		answer := strings.TrimSpace(msg.text)
		if answer == "" {
			answer = strings.TrimSpace(msg.value)
			if n, err := strconv.Atoi(answer); err == nil && n >= 0 && n < len(a.options) {
				answer = a.options[n]
			}
		}
		if answer == "" {
			return refuse()
		}
		r.askFor, r.askID, r.askOptions = nil, "", nil
		m.pending = nil
		m.questionInput.Reset()
		m.status = "Continuing"
		m.addBlock("notice", "Answered from your phone", answer)
		select {
		case a.reply <- answer:
		default:
		}
		return waitApproval(m.approvalQueue)
	}
	value := strings.ToLower(strings.TrimSpace(msg.value))
	switch value {
	case "allow", "yes", "true", "y", "decline", "no", "false", "n":
		approved := value == "allow" || value == "yes" || value == "true" || value == "y"
		label := "Yes, once"
		if !approved {
			label = "No, and tell Mr. Code what to do instead"
		}
		for _, o := range r.askOptions {
			if approved && o.Value == "allow" || !approved && o.Value == "decline" {
				label = o.Label
			}
		}
		r.askFor, r.askID, r.askOptions = nil, "", nil
		m.pending = nil
		m.addBlock("notice", "Answered from your phone", label)
		if approved {
			m.status = "Running approved action"
		} else {
			m.status = "Denied"
		}
		select {
		case a.answer <- approved:
		default:
		}
		return func() tea.Msg { return approvalDoneMsg{approved: approved} }
	case "session", "always":
		// The same rules, the same saved rule and the same notices the
		// terminal's s and a keys produce. A card with no rules does not
		// offer either choice.
		if len(a.rules) == 0 {
			return refuse()
		}
		label := ""
		for _, o := range r.askOptions {
			if o.Value == value {
				label = o.Label
			}
		}
		if label == "" {
			labels, _ := approvalCardText(a, 100)
			label = labels[value]
		}
		r.askFor, r.askID, r.askOptions = nil, "", nil
		m.addBlock("notice", "Answered from your phone", label)
		var cmd tea.Cmd
		if value == "session" {
			cmd = m.applySessionAllow()
		} else {
			cmd = m.applyAlwaysAllow()
		}
		if cmd == nil {
			return func() tea.Msg { return approvalDoneMsg{approved: true} }
		}
		return cmd
	default:
		return refuse()
	}
}

// applySessionAllow does what the terminal's s key does: allow this step for
// the rest of the session and write the notice. With no rules on the card it
// does nothing. The terminal key and a phone answer both call it.
func (m *model) applySessionAllow() tea.Cmd {
	if m.pending == nil || len(m.pending.rules) == 0 {
		return nil
	}
	for _, pattern := range m.pending.sessionScope() {
		m.sessionRules = append(m.sessionRules, approvalRule{Tool: m.pending.tool, Pattern: pattern, Action: "allow"})
	}
	m.addBlock("notice", "Allowed for this session", m.pending.sessionLabel()+" — until Mr. Code closes.")
	m.pending.answer <- true
	m.pending = nil
	return func() tea.Msg { return approvalDoneMsg{approved: true} }
}

// applyAlwaysAllow does what the terminal's a key does: save an allow rule
// for this step — in this project for the project's own files and app, in
// every project otherwise — and write the notice. With no rules on the card
// it does nothing. The terminal key and a phone answer both call it.
func (m *model) applyAlwaysAllow() tea.Cmd {
	if m.pending == nil || len(m.pending.rules) == 0 {
		return nil
	}
	where, everywhere := "in every project", ruleEverywhere(m.pending.tool)
	if !everywhere {
		where = "in this project"
	}
	var err error
	for _, pattern := range m.pending.rules {
		if err == nil {
			err = m.addRule(m.pending.tool, pattern, "allow", everywhere)
		}
	}
	if err != nil {
		m.addBlock("notice", "Approval not saved", "Allowed this once. The rule could not be saved: "+err.Error())
	} else {
		m.addBlock("notice", "Approval saved", m.pending.rule+" — allowed "+where+". Use /rules to change it.")
	}
	m.pending.answer <- true
	m.pending = nil
	return func() tea.Msg { return approvalDoneMsg{approved: true} }
}

// remoteMessage handles a chat message typed on the phone: held like a typed
// message while a card is open, otherwise it enters through queueEnter, the
// same path the terminal box uses (message hooks, queuing while busy), after
// a From your phone notice so the terminal shows where it came from.
func (m *model) remoteMessage(text string) tea.Cmd {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if m.pending != nil {
		m.queued = append(m.queued, text)
		return nil
	}
	m.addBlock("notice", "From your phone", text)
	return m.queueEnter(text)
}

// handleRemote runs /remote-control and its off and unlink subcommands.
func (m *model) handleRemote(text string) tea.Cmd {
	arg := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(text, "/remote-control")))
	switch arg {
	case "off":
		if m.remote != nil {
			m.remote.close()
		}
		m.addBlock("notice", "Nod", "Nod is off. This session stays in the terminal only.")
		return nil
	case "unlink":
		return m.remoteUnlink()
	case "":
		return m.remoteStart()
	default:
		m.addBlock("notice", "Nod", "Use /remote-control, /remote-control off, or /remote-control unlink.")
		return nil
	}
}

// remoteStart turns Nod on: it dials the daemon's socket, starting
// `nod --ensure` when it is not listening yet, sends hello and ensure-link,
// and waits for the link reply that becomes the T1 card.
func (m *model) remoteStart() tea.Cmd {
	dir := nodStateDir()
	sock := filepath.Join(dir, "nod.sock")
	if m.remote == nil {
		m.remote = &remote{m: m, linkCh: make(chan remoteLink, 1)}
	}
	r := m.remote
	if !r.connected() {
		c, tok, err := remoteDial(dir)
		if err != nil {
			reason, ok := ensureNod(sock, dir)
			if !ok {
				m.remoteFailed(reason)
				return nil
			}
			c, tok, err = remoteDial(dir)
		}
		if err != nil {
			m.remoteFailed("nod did not start")
			return nil
		}
		r.mu.Lock()
		r.conn = c
		r.token = tok
		r.mu.Unlock()
		r.askFor, r.askID, r.askOptions = nil, "", nil
		r.mirrored, r.lastFingerprint = false, 0
		go r.readLoop(c)
	}
	project := "project"
	if m.root != "" {
		if base := filepath.Base(m.root); base != "" && base != "." && base != string(filepath.Separator) {
			project = base
		}
	}
	hello := map[string]any{"type": "hello", "project": project, "window": strconv.Itoa(os.Getpid()), "version": remoteVersion}
	// On a loopback TCP transport (Windows without AF_UNIX) the first line
	// must carry the token from bridge.json; on the unix socket it is empty
	// and left out.
	if tok := r.token; tok != "" {
		hello["token"] = tok
	}
	r.sendJSON(hello)
	// Drop any stale reply before asking for a fresh link.
	select {
	case <-r.linkCh:
	default:
	}
	r.sendJSON(map[string]any{"type": "ensure-link"})
	return r.waitLink()
}

// waitLink waits for the daemon's link reply without blocking the screen.
func (r *remote) waitLink() tea.Cmd {
	return func() tea.Msg {
		select {
		case l := <-r.linkCh:
			return remoteLinkMsg{link: l}
		case <-time.After(remoteLinkWait):
			return remoteLinkMsg{err: errors.New("no reply from nod")}
		}
	}
}

// remoteShowLink prints the T1 card from the daemon's link reply.
func (m *model) remoteShowLink(msg remoteLinkMsg) {
	if msg.err != nil {
		m.remoteFailed(msg.err.Error())
		return
	}
	if msg.link.Error != "" {
		m.remoteFailed(msg.link.Error)
		return
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	title, body := remoteCard(msg.link, remoteLocalURL(nodStateDir()), width)
	m.addBlock("notice", title, body)
}

// qrSentinel is the line that marks where the QR block starts inside a
// notice body. The renderer prints the lines after it literally (no
// markdown, no wrapping) and leaves the sentinel itself out.
const qrSentinel = "QR:"

// splitQRBody splits a card body at its qrSentinel line: the lines before it,
// the QR block lines right after it (every one made only of half-blocks and
// spaces once its colours are stripped) and the lines after the block.
// ok is false when the body has no sentinel line, so callers keep their
// normal rendering.
func splitQRBody(body string) (before, block, after []string, ok bool) {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if line != qrSentinel {
			continue
		}
		j := i + 1
		for j < len(lines) && qrLineRunes(lines[j]) {
			j++
		}
		return lines[:i], lines[i+1 : j], lines[j:], true
	}
	return lines, nil, nil, false
}

// qrLineRunes are the only characters a QR block line is made of once its
// colours are stripped: the half-blocks and the space.
func qrLineRunes(line string) bool {
	plain := ansi.Strip(line)
	if plain == "" {
		return false
	}
	for _, r := range plain {
		switch r {
		case '█', '▀', '▄', ' ':
		default:
			return false
		}
	}
	return true
}

// localPort reads the port out of the loopback address the daemon listens
// on (http://127.0.0.1:8790); 8790 when it cannot be read.
func localPort(local string) string {
	if i := strings.LastIndex(local, ":"); i >= 0 && i+1 < len(local) {
		if p := local[i+1:]; p != "" {
			for _, r := range p {
				if r < '0' || r > '9' {
					return strconv.Itoa(remoteDefaultPort)
				}
			}
			return p
		}
	}
	return strconv.Itoa(remoteDefaultPort)
}

// remoteCard is the T1 guide card: what Nod is, a QR for the phone camera,
// the address and the pairing code, the home-screen steps, or — when the
// phone cannot reach this computer yet — the one next step to fix it. width
// is the terminal width; the QR is left out when it does not fit.
func remoteCard(link remoteLink, local string, width int) (string, string) {
	if width <= 0 {
		width = 80
	}
	url := strings.TrimSpace(link.URL)
	mode := strings.ToLower(strings.TrimSpace(link.Mode))
	if mode == "" {
		// Older daemons sent no mode: infer it from the url.
		if url == "" {
			mode = "missing"
		} else {
			mode = "ready"
		}
	}
	if mode == "ready" && url == "" {
		mode = "missing"
	}
	switch mode {
	case "missing":
		lines := []string{
			"Your Mr. Code session on your phone needs a way for the phone to reach this computer.",
			"",
			"1. Install Tailscale (free): https://tailscale.com/download",
			"2. Sign in on this computer, then type /remote-control again.",
			"",
			"On this computer only (not from a phone): " + local,
		}
		if link.Paired {
			lines = append(lines, "Your phone was linked before — after Tailscale is on, type /remote-control again and open the same address.")
		}
		lines = append(lines, "Stop it with /remote-control off.")
		return "Nod · phone remote needs Tailscale", strings.Join(lines, "\n")

	case "funnel_failed":
		reason := strings.Join(strings.Fields(ansi.Strip(link.Reason)), " ")
		if reason == "" {
			reason = "Tailscale did not say why"
		}
		lines := []string{
			"Tailscale is installed, but Funnel is off: " + reason,
			"",
			"1. Open Tailscale on this computer, or run: tailscale funnel " + localPort(local),
			"2. Turn Funnel on, then type /remote-control again.",
		}
		return "Nod · phone remote needs Funnel on", strings.Join(lines, "\n")
	}

	qrl, ok := qrBlock(url, width)
	if link.Paired {
		lines := []string{"Open on your phone: " + accentBold.Render(url), ""}
		if ok {
			lines = append(lines, qrSentinel)
			lines = append(lines, qrl...)
			lines = append(lines, "")
		}
		lines = append(lines, "Forget the phone: /remote-control unlink")
		return "Nod · phone linked", strings.Join(lines, "\n")
	}

	lines := []string{
		"Your Mr. Code session on your phone. Keep Mr. Code open on this computer.",
		"",
		"Scan this with your phone camera:",
	}
	if ok {
		lines = append(lines, qrSentinel)
		lines = append(lines, qrl...)
	} else {
		lines = append(lines, "Terminal too narrow for the QR — widen the window and type /remote-control again.")
	}
	lines = append(lines,
		"",
		"Or type it: "+accentBold.Render(url),
		"Pairing code: "+accentBold.Render(link.Code)+"   (works once, expires in 10 minutes)",
		"",
		"On iPhone: in Safari, tap Share → Add to Home Screen.",
		"On Android: in Chrome, tap ⋮ → Add to Home screen.",
		"",
		"Only your paired phone can see or answer. Stop it with /remote-control off.",
	)
	return "Nod · phone remote is on", strings.Join(lines, "\n")
}

// remoteFailed prints the one line for a companion that cannot run; the
// session carries on unchanged.
func (m *model) remoteFailed(reason string) {
	reason = strings.TrimRight(strings.TrimSpace(reason), ".")
	if reason == "" {
		reason = "not connected"
	}
	m.addBlock("notice", "Nod", "Nod is off ("+reason+"). Mr. Code works as normal.")
}

// remoteUnlink forgets the paired phone through the daemon.
func (m *model) remoteUnlink() tea.Cmd {
	r := m.remote
	if r == nil || !r.connected() {
		m.addBlock("notice", "Nod", "Nod is off (not connected). Mr. Code works as normal.")
		return nil
	}
	r.expectUnlinked = true
	r.sendJSON(map[string]any{"type": "unlink"})
	m.addBlock("notice", "Nod", "The phone is unlinked. Type /remote-control to pair again.")
	return nil
}

// remoteUnlinked handles the daemon's unlinked line: the bridge drops its
// connection and the session stays in the terminal.
func (m *model) remoteUnlinked() {
	r := m.remote
	if r == nil {
		return
	}
	expected := r.expectUnlinked
	r.expectUnlinked = false
	r.close()
	if !expected {
		m.addBlock("notice", "Nod", "The phone is unlinked. Type /remote-control to pair again.")
	}
}

// remoteLost handles a socket the daemon closed while it was in use.
func (m *model) remoteLost() {
	r := m.remote
	if r == nil {
		return
	}
	r.askFor, r.askID, r.askOptions = nil, "", nil
	r.mirrored, r.lastFingerprint = false, 0
	m.addBlock("notice", "Nod", "Nod is off (connection closed). Mr. Code works as normal.")
}

// nodStateDir is where nod keeps its socket: NOD_DIR, or ~/.agent-phone.
func nodStateDir() string {
	if d := strings.TrimSpace(os.Getenv("NOD_DIR")); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".agent-phone")
	}
	return ".agent-phone"
}

// remoteLocalURL is the loopback address the daemon listens on, taken from
// its config.json (8790 by default).
func remoteLocalURL(stateDir string) string {
	if data, err := os.ReadFile(filepath.Join(stateDir, "config.json")); err == nil {
		var cfg struct {
			Port int `json:"port"`
		}
		if json.Unmarshal(data, &cfg) == nil && cfg.Port > 0 {
			return "http://127.0.0.1:" + strconv.Itoa(cfg.Port)
		}
	}
	return remoteLocalAddr
}

// remoteDial opens the bridge connection for the state folder dir and
// returns the token the first line must carry (empty for the unix socket).
// The transport itself lives in internal/nod/daemon: the unix socket on
// macOS and Linux, loopback TCP plus a token from the state folder's
// bridge.json on Windows without AF_UNIX.
func remoteDial(dir string) (net.Conn, string, error) {
	return daemon.DialBridge(dir)
}

// ensureNod starts the Nod daemon in the background and waits up to 10
// seconds for it to answer. Nod is built into mrcode: the command is this
// same executable in its hidden nod-daemon mode (`mrcode nod-daemon
// --ensure --dir <state>`), so no separate nod program is needed. It
// returns the plain reason when the daemon cannot run.
func ensureNod(sock, dir string) (string, bool) {
	bin := nodBinary()
	if bin == "" {
		return "nod is not installed", false
	}
	// A test binary never launches a background daemon.
	if strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe") {
		return "nod is not running", false
	}
	cmd := exec.Command(bin, "nod-daemon", "--ensure", "--dir", dir)
	cmd.Env = append(os.Environ(), "NOD_DIR="+dir)
	if err := cmd.Start(); err != nil {
		return "nod could not start", false
	}
	go func() { _ = cmd.Wait() }()
	deadline := time.Now().Add(remoteDialWait)
	for time.Now().Before(deadline) {
		if c, _, err := remoteDial(dir); err == nil {
			_ = c.Close()
			return "", true
		}
		time.Sleep(remoteDialStep)
	}
	return "nod did not start", false
}

// nodBinary is the program that runs the hidden nod-daemon mode: the
// running mrcode executable itself, because Nod is built into it. NOD_BIN
// still overrides it (tests and unusual installs).
func nodBinary() string {
	if env := strings.TrimSpace(os.Getenv("NOD_BIN")); env != "" {
		if fi, err := os.Stat(env); err == nil && !fi.IsDir() {
			return env
		}
		return ""
	}
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	return self
}
