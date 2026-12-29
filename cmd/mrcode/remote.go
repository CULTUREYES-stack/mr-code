package main

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
// (built in; its state is in ~/.agent-phone). Everything here is off until the owner types
// /remote-control: no socket is dialed, no goroutine runs, nothing is written.
//
// Over <state dir>/nod.sock (newline-delimited JSON) the bridge sends hello,
// ensure-link, ask, ask_closed, already_answered, blocks, status and unlink;
// the daemon sends link, answer, message and unlinked back.
const (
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
	Image     string `json:"image"`
	Name      string `json:"name"`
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
	// From an editor: the number of the line, more than one picture, and the
	// servers it gives the chat.
	N       int64           `json:"n"`
	Images  []string        `json:"images"`
	Servers json.RawMessage `json:"servers"`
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
	n     int64
}

// remoteMessageMsg is a chat message typed on the phone.
// image is a picture sent with it, and name its file name.
type remoteMessageMsg struct {
	text  string
	image []byte
	name  string
	more  [][]byte
	n     int64
}

// remoteStopMsg stops the work, as Esc does; leaving only leaves a question
// with no answer.
type remoteStopMsg struct{ leaving bool }

// remoteServersMsg are the MCP servers an editor gives its chat.
type remoteServersMsg struct {
	servers json.RawMessage
	n       int64
}

// remoteLinkMsg carries the daemon's link reply to the Update loop.
type remoteLinkMsg struct {
	link remoteLink
	err  error
}

// remoteClosedMsg says the daemon closed the socket while it was in use.
type remoteClosedMsg struct{}

// remoteUnlinkedMsg says the daemon forgot the paired phone.
type remoteUnlinkedMsg struct {
	failed string // why it could not
}

// remoteRejoinMsg carries a fresh connection made after the link dropped
// (or the reason none could be made).
type remoteRejoinMsg struct {
	conn   net.Conn
	token  string
	reason string
}

// remoteRejoinWaits are the pauses before each try to join the link again
// after it dropped; after the last, Nod says it is off.
var remoteRejoinWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second, 30 * time.Second}

// replaceOldNod stops a phone link left running by an older Mr. Code
// (tests swap it out: their fake link is not a real daemon).
var replaceOldNod = daemon.ReplaceOld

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
	PhoneKey     bool             `json:"phoneKey,omitempty"`
	Options      []remoteOption   `json:"options"`
	Highlighted  string           `json:"highlighted"`
	Irreversible bool             `json:"irreversible"`
	Tag          string           `json:"tag"`
	Tool         string           `json:"tool"`
	// A screen (a list, a step, the plan card, a side card) carries these.
	Text string `json:"text,omitempty"`
	Mono bool   `json:"mono,omitempty"`
	// Table is a Status, Usage or State card's rows, coloured by meaning.
	Table   []remoteInfoRow `json:"table,omitempty"`
	Rows    []remoteRow     `json:"rows,omitempty"`
	Field   *remoteField    `json:"field,omitempty"`
	Index   int             `json:"index,omitempty"`
	Lasting bool            `json:"lasting,omitempty"`
}

// cardWordsAsk is the phone's box for words that go with a card's answer.
const cardWordsAsk = "Add your words (optional), then choose"

// remoteBlock is one transcript block in the phone's mirror.
type remoteBlock struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ToolState string `json:"toolState"`
	Streaming bool   `json:"streaming"`
	// Clock is when it was written, or for a finished step how and when it
	// ended ("done at 14:32"), as the terminal shows it.
	Clock string `json:"clock,omitempty"`
	// Detail is what a step did, shown when it is opened: who ran it, the
	// command, or Main's words to the Coder or an advisor.
	Detail string `json:"detail,omitempty"`
	// Group, on the first of a run of steps the terminal folds into one line,
	// is that line, and GroupSize how many steps it holds.
	Group     string `json:"group,omitempty"`
	GroupSize int    `json:"groupSize,omitempty"`
	// Fold is what stays on screen of a long message to or from an advisor
	// until it is opened.
	Fold string `json:"fold,omitempty"`
	// ID is for an editor, which gets each block once.
	ID string `json:"id,omitempty"`
	// Tool names a step for an editor; the phone gets only "thinking", which
	// it shows open.
	Tool string `json:"tool,omitempty"`
}

type remoteBlocks struct {
	Type   string        `json:"type"`
	Blocks []remoteBlock `json:"blocks"`
}

type remoteTask struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	Total int    `json:"total"`
	// Served is who really answered last for the one who builds.
	Served string `json:"served,omitempty"`
}

type remoteStatus struct {
	Type   string     `json:"type"`
	Busy   bool       `json:"busy"`
	Status string     `json:"status"`
	Task   remoteTask `json:"task"`
	// Back is what the phone wrote and Mr. Code did not take: it goes back
	// into the phone's own box, once for each N.
	Back remoteBack `json:"back"`
	// For an editor: the last line it sent that was taken, the card that is
	// open, the plan's tasks, and what the chat holds and has cost.
	Took     int64        `json:"took,omitempty"`
	Card     string       `json:"card,omitempty"`
	Starting bool         `json:"starting,omitempty"` // servers are connecting
	Steps    []remoteStep `json:"steps,omitempty"`
	Used     int          `json:"used,omitempty"`
	Size     int          `json:"size,omitempty"`
	Spent    float64      `json:"spent,omitempty"`
}

// remoteStep is one task of the plan, in an editor's words.
type remoteStep struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

type remoteBack struct {
	N    int64  `json:"n"`
	Text string `json:"text"`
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
	askFor     *approvalMsg
	askID      string
	askOptions []remoteOption
	// askKey is the card on the phone now (an approval or a screen) and
	// askSig its last words sent, so a changed card is sent again.
	askKey any
	askSig string
	// factsSig is the header and footer facts last sent, so a frame that
	// changes nothing sends nothing.
	factsSig        string
	lastFingerprint uint64
	sent            pace
	mirrored        bool
	// wanted: /remote-control turned the link on and neither off nor unlink
	// turned it off, so a dropped link is joined again by itself.
	wanted  bool
	retries int
	// showCode: the owner asked for a code for one more phone.
	showCode bool
	// starting: /remote-control is connecting in the background.
	starting  bool
	cancelled bool // turned off while it was starting
	// unlinking: the connection being made is only to forget the phones.
	unlinking bool
	// editor: the other end is a code editor, not the phone link.
	editor bool
	took   int64
}

// inEditor reports a chat shown by a code editor.
func (m *model) inEditor() bool { return m.remote != nil && m.remote.editor }

// answeredFrom is the line in the chat for an answer given elsewhere.
func answeredFrom(place string) string { return "Answered from your " + place }

func (m *model) answeredHere() string {
	if m.inEditor() {
		return answeredFrom("editor")
	}
	return answeredFrom("phone")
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
	var line bytes.Buffer
	encoder := json.NewEncoder(&line)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(v) != nil {
		return
	}
	data := line.Bytes()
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
	r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
	r.mirrored, r.lastFingerprint, r.factsSig = false, 0, ""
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
			r.deliver(remoteAnswerMsg{id: l.ID, value: l.Value, text: l.Text, n: l.N})
		case "message":
			image, _ := base64.StdEncoding.DecodeString(l.Image)
			msg := remoteMessageMsg{text: l.Text, image: image, name: l.Name, n: l.N}
			for _, picture := range l.Images {
				if data, err := base64.StdEncoding.DecodeString(picture); err == nil {
					msg.more = append(msg.more, data)
				}
			}
			r.deliver(msg)
		case "stop", "leave":
			r.deliver(remoteStopMsg{leaving: l.Type == "leave"})
		case "servers":
			r.deliver(remoteServersMsg{servers: l.Servers, n: l.N})
		case "unlinked":
			r.deliver(remoteUnlinkedMsg{})
		case "unlink_failed":
			r.deliver(remoteUnlinkedMsg{failed: cmp.Or(l.Reason, "no reason given")})
		}
	}
	_ = c.Close() // a line too long to read leaves it open
	r.mu.Lock()
	wasActive := r.conn == c
	if wasActive {
		r.conn = nil
	}
	r.mu.Unlock()
	if wasActive {
		r.deliver(remoteClosedMsg{})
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
	// One card at a time: the one waiting for an answer, else the screen
	// the terminal shows beside the chat.
	var key any
	var ask *remoteAsk
	if m.pending != nil {
		a := m.remoteAsk("", m.pending)
		key, ask = m.pending, &a
	} else {
		key, ask = m.remoteScreen()
	}
	if key != r.askKey {
		if r.askKey != nil && r.askID != "" {
			r.sendJSON(map[string]any{"type": "ask_closed", "id": r.askID})
		}
		r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, key, ""
		if key != nil {
			r.askID = remoteNewID()
		}
		if m.pending != nil {
			r.askFor, r.askOptions = m.pending, ask.Options
		}
	}
	if ask != nil {
		ask.ID = r.askID
		if sig, err := json.Marshal(ask); err == nil && string(sig) != r.askSig {
			r.askSig = string(sig)
			r.sendJSON(ask)
			// An editor shows a card at the status that follows it.
			r.mirrored = r.mirrored && !r.editor
		}
	}
	if (m.busy || m.working) && !r.sent.due() {
		return // a tick or the end of the turn sends it
	}
	defer r.sent.took(time.Now())
	if facts, err := json.Marshal(m.remoteFacts()); err == nil && string(facts) != r.factsSig {
		r.factsSig = string(facts)
		r.sendJSON(json.RawMessage(facts))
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
// prompt and options; a secret carries its key name and why, and the phone
// may type the key.
func (m *model) remoteAsk(id string, a *approvalMsg) remoteAsk {
	ask := remoteAsk{
		Type:         "ask",
		ID:           id,
		Prompt:       ansi.Strip(a.prompt),
		Irreversible: a.irreversible,
		Tool:         a.tool,
		Options:      []remoteOption{},
	}
	switch {
	case a.reply != nil && a.secret != "":
		ask.Kind = "secret"
		ask.Secret = a.secret
		ask.PhoneKey = true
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
		ask.Field = &remoteField{Placeholder: cardWordsAsk}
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
	write(m.queued...)
	if m.inEditor() {
		write(strconv.FormatInt(m.remote.took, 10), m.remote.askID, strconv.Itoa(m.lastPromptTokens), strconv.Itoa(m.mcpPending))
	}
	write(strconv.FormatInt(m.phoneBack.N, 10))
	write(strconv.Itoa(len(m.blocks)), strconv.FormatBool(m.busy), strconv.FormatBool(m.working), ansi.Strip(m.status), strconv.Itoa(m.streamBlock))
	for i, b := range m.blocks {
		write(b.kind, b.title, b.toolState, strconv.Itoa(len(b.body)))
		if i >= len(m.blocks)-remoteMaxBlocks {
			write(b.actor, b.detail)
		}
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
	whole := m.inEditor() // its lines have no size, and it is sent each block once
	if len(m.blocks) > remoteMaxBlocks && !whole {
		start = len(m.blocks) - remoteMaxBlocks
	}
	blocks := make([]remoteBlock, 0, len(m.blocks)-start)
	ids := map[string]bool{}
	group, groupSize := "", 0 // of the run that begins, for its first step shown
	for i, groupEnd := start, start; i < len(m.blocks); i++ {
		b := m.blocks[i]
		if b.kind == "notice" && strings.HasPrefix(ansi.Strip(b.title), "Nod") {
			continue // the phone link's own cards stay in the terminal
		}
		// The same runs of steps the terminal folds, folded on the phone too.
		if i >= groupEnd {
			groupEnd = m.activityEnd(i)
			if end, own := m.ownRun(i, groupEnd); own {
				i = end - 1
				continue
			}
			if groupEnd > i {
				group = strings.TrimSuffix(ansi.Strip(m.activitySummary(i, groupEnd)), " · click or Ctrl+O to open")
				for _, step := range m.blocks[i:groupEnd] {
					if !m.ownStep(step) {
						groupSize++
					}
				}
			}
		}
		if m.ownStep(b) {
			continue
		}
		block := remoteBlock{
			Kind:      b.kind,
			Title:     ansi.Strip(b.title),
			Body:      remoteBody(b.kind, ansi.Strip(b.body)),
			ToolState: b.toolState,
			Streaming: b.kind == "assistant" && m.streamBlock > 0 && i == m.streamBlock-1,
			Clock:     messageClock(b) + doneClock(b),
			Detail:    remoteCapBody(strings.TrimSpace(ansi.Strip(b.actor + "\n" + b.detail))),
		}
		if m.bubble(b) && b.toolName == "thinking" {
			block.Tool = b.toolName
			block.Clock = b.elapsed()
		} else if m.bubble(b) && b.toolState != "Running" && !whole {
			lines, _ := briefRows(b, remoteBriefWidth)
			block.Fold = remoteCapBody(ansi.Strip(strings.Join(lines, "\n")))
		}
		if whole {
			block.Tool = b.toolName
			block.Clock = messageClock(b) + doneClock(b)
			block.ID = fmt.Sprintf("%s-%d-%s", b.kind, b.at.UnixNano(), b.toolID)
			for n := 2; ids[block.ID]; n++ {
				block.ID = fmt.Sprintf("%s-%d-%s-%d", b.kind, b.at.UnixNano(), b.toolID, n)
			}
			ids[block.ID] = true
			if b.kind != "tool" || b.toolName == "thinking" {
				block.Body = ansi.Strip(b.body)
			}
		}
		if b.folds {
			block.Fold = remoteFold(ansi.Strip(b.body))
			if b.toMain {
				block.Fold = toMain
			}
		}
		block.Group, block.GroupSize, group, groupSize = group, groupSize, "", 0
		blocks = append(blocks, block)
	}
	// What waits its turn is shown where the owner sent it.
	for _, text := range m.queued {
		blocks = append(blocks, remoteBlock{Kind: "user", Title: waitingTitle, Body: remoteCapBody(ansi.Strip(text))})
	}
	for !whole && len(blocks) > 1 && remoteSize(blocks) > remoteMaxLine {
		blocks = blocks[len(blocks)/4+1:]
	}
	return remoteBlocks{Type: "blocks", Blocks: blocks}
}

// remoteBriefWidth is how much of one long line the phone gets of the few a
// step keeps on screen; it wraps them itself.
const remoteBriefWidth = 200

// remoteMaxLine keeps a chat under what the link takes in one line (8 MB).
const remoteMaxLine = 6 << 20

// remoteSize is the most room the blocks can take as JSON: a control
// character, a quote or a backslash becomes up to six bytes.
func remoteSize(blocks []remoteBlock) int {
	size := 0
	for _, b := range blocks {
		size += 256
		for _, text := range []string{b.Title, b.Body, b.Detail, b.Fold, b.Group} {
			size += len(text)
			for _, c := range text {
				switch {
				case c == '"', c == '\\', c == '\n', c == '\t', c == '\r':
					size++
				case c < ' ', c == utf8.RuneError:
					size += 5
				}
			}
		}
	}
	return size
}

// remoteFold is the start of a message the terminal folds, an advisor's
// answer. A short one is whole.
func remoteFold(body string) string {
	const most = 300
	body = strings.TrimSpace(body)
	if strings.Count(body, "\n") <= foldedLines && len(body) <= most {
		return ""
	}
	first := body
	if len(first) > most {
		first = strings.ToValidUTF8(first[:most], "") + "…"
	}
	return first
}

// remoteBody caps a block's body; a step's output keeps its end, where
// the result and any error are, and says the start was cut.
func remoteBody(kind, s string) string {
	if kind != "tool" || len(s) <= remoteMaxBody {
		return remoteCapBody(s)
	}
	const mark = "… (start cut; the full output is in the terminal)\n"
	cut := len(s) - (remoteMaxBody - len(mark))
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return mark + s[cut:]
}

// remoteCapBody keeps a block's body to 8 KB, and says when it is cut.
func remoteCapBody(s string) string {
	if len(s) <= remoteMaxBody {
		return s
	}
	const mark = "\n… (cut; the rest is in the terminal)"
	cut := remoteMaxBody - len(mark)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

// remoteStatus is the status line: busy, status words and the plan's current
// task.
func (m *model) remoteStatus() remoteStatus {
	st := remoteStatus{
		Type:   "status",
		Busy:   m.busy || m.working,
		Status: ansi.Strip(m.status),
		Task:   m.remoteTask(),
		Back:   m.phoneBack,
	}
	if m.inEditor() {
		st.Starting = m.mcpPending > 0
		st.Took, st.Card, st.Used, st.Size = m.remote.took, m.remote.askID, m.lastPromptTokens, m.contextLimits[m.modelName]
		if m.spend != nil {
			m.spend.mu.Lock()
			st.Spent = m.spend.chatSpent
			m.spend.mu.Unlock()
		}
		if m.blueprintLocked {
			for _, row := range m.board.Rows {
				state := "pending"
				if row.Passed {
					state = "completed"
				} else if row.ID == m.board.NextID {
					state = "in_progress"
				}
				st.Steps = append(st.Steps, remoteStep{Content: row.Name, Priority: "medium", Status: state})
			}
		}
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
				return remoteTask{N: i + 1, Title: row.Name, Total: b.Total, Served: m.builderNow()}
			}
		}
		return remoteTask{N: 1, Title: b.NextName, Total: b.Total}
	}
	checked := b.Total - len(b.Judged)
	if checked > 0 && b.Built == checked && !b.Pending && len(b.Rows) > 0 {
		return remoteTask{N: checked, Title: b.Rows[len(b.Rows)-1].Name, Total: b.Total}
	}
	return remoteTask{}
}

// remoteApplyAnswer handles a phone's answer to the pending card: an
// approval goes into the same answer channel the terminal keys use, a
// question into its reply channel. First answer wins: with no matching
// pending card the daemon is told already_answered. A key goes to the same
// reply channel the terminal's hidden field uses, and is never shown.
func (m *model) remoteApplyAnswer(msg remoteAnswerMsg) tea.Cmd {
	r := m.remote
	if r == nil {
		return nil
	}
	refuse := func() tea.Cmd {
		r.sendJSON(map[string]any{"type": "already_answered", "id": msg.id})
		if m.pending != nil && r.askFor == m.pending && r.askID == msg.id {
			// The card still waits: the phone gets it again, as a new one.
			r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
		}
		return nil
	}
	if m.pending == nil && r.askKey != nil && r.askID == msg.id {
		if key, _ := m.remoteScreen(); key == r.askKey && msg.value != "" {
			// The card stays: the phone gets it again as it is after the answer.
			r.askSig = ""
			return m.remoteAnswerScreen(msg.value, msg.text)
		}
	}
	if m.pending == nil || r.askID == "" || r.askID != msg.id || r.askFor != m.pending {
		return refuse()
	}
	a := m.pending
	if a.answer == nil && a.reply == nil {
		return refuse()
	}
	if a.secret != "" {
		key := strings.TrimSpace(msg.value)
		if key == "" {
			return refuse()
		}
		r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
		m.pending = nil
		m.questionInput.Reset()
		m.status = "Continuing"
		m.addBlock("notice", "Key given from your phone", a.secret)
		select {
		case a.reply <- key:
		default:
		}
		return waitApproval(m.approvalQueue)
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
		r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
		m.pending = nil
		m.questionInput.Reset()
		m.status = "Continuing"
		m.addBlock("notice", m.answeredHere(), answer)
		select {
		case a.reply <- answer:
		default:
		}
		return m.goOnAfter(a, answer)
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
		r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
		m.addBlock("notice", m.answeredHere(), label)
		m.keepCardWords()
		said := m.sayWords(msg.text)
		m.pending = nil
		if approved {
			m.status = "Running approved action"
		} else {
			m.status = "Denied"
		}
		select {
		case a.answer <- approved:
		default:
		}
		return withWords(func() tea.Msg { return approvalDoneMsg{approved: approved} }, said)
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
		r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
		m.addBlock("notice", m.answeredHere(), label)
		m.keepCardWords()
		said := m.sayWords(msg.text)
		var cmd tea.Cmd
		if value == "session" {
			cmd = m.applySessionAllow()
		} else {
			cmd = m.applyAlwaysAllow()
		}
		if cmd == nil {
			cmd = func() tea.Msg { return approvalDoneMsg{approved: true} }
		}
		return withWords(cmd, said)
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
		m.sessionRules = append(m.sessionRules, approvalRule{Tool: m.pending.tool, Pattern: pattern, Action: "allow", Offline: networkClosed(m.pending.prompt)})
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
			err = m.allowRule(approvalRule{Tool: m.pending.tool, Pattern: pattern, Action: "allow", Global: everywhere, Offline: networkClosed(m.pending.prompt)})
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
// same path the terminal box uses (message hooks, queuing while busy). The
// message itself is the only line it adds: no notice repeats it.
func (m *model) remoteMessage(text string, image []byte, name string) tea.Cmd {
	text = strings.TrimSpace(text)
	if len(image) > 0 {
		// Kept with the chat as a pasted picture is, named in the message.
		token, err := m.attachImage(image, name)
		if err != nil {
			m.addBlock("notice", "Picture from your phone", "Not attached: "+err.Error())
			return nil
		}
		text = strings.TrimSpace(token + " " + text)
	}
	if text == "" {
		return nil
	}
	if m.pending != nil {
		// The card waits for its answer first; the line follows it.
		m.queued = append(m.queued, text)
		return nil
	}
	if m.planReviewOpen() {
		// Writing leaves the plan card, as typing does.
		m.leaveCard()
	}
	// What is half typed at the keyboard is not this message's to take.
	draft, unsent := m.input.Value(), m.unsent
	m.input.Reset()
	m.unsent, m.phoneBack.Text = "", ""
	// The same path as Enter at the terminal: a command, a side question,
	// a shell line or a message.
	waiting := len(m.waiting)
	_, cmd := m.submitLine(text)
	if len(m.waiting) > waiting {
		m.phoneWaiting = append(m.phoneWaiting, m.waiting[waiting:]...)
	}
	if back := m.input.Value(); back != "" {
		m.phoneBack = remoteBack{N: time.Now().UnixMilli(), Text: back}
	}
	m.unsent = unsent
	m.input.SetValue(draft)
	m.input.CursorEnd()
	return cmd
}

// backToPhone returns unread messages to the phone that wrote them, and gives
// the rest, or all of them when no phone is linked.
func (m *model) backToPhone(drafts []string) []string {
	if m.remote == nil || !m.remote.connected() {
		return drafts
	}
	var here, there []string
	for _, text := range drafts {
		if i := slices.Index(m.phoneWaiting, text); i >= 0 {
			m.phoneWaiting = slices.Delete(m.phoneWaiting, i, i+1)
			there = append(there, text)
		} else {
			here = append(here, text)
		}
	}
	if len(there) > 0 {
		m.phoneBack = remoteBack{N: time.Now().UnixMilli(), Text: strings.Join(there, "\n")}
	}
	return here
}

// handleRemote runs /remote-control and its off and unlink subcommands.
func (m *model) handleRemote(text string) tea.Cmd {
	if m.inEditor() {
		m.addBlock("notice", "Nod", "This chat is in your editor. Open it in a terminal to use the phone: mrcode -r.")
		return nil
	}
	arg := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(text, "/remote-control")))
	switch arg {
	case "off":
		if m.remote != nil {
			m.remote.wanted, m.remote.cancelled = false, m.remote.starting
			if m.remote.connected() {
				m.remote.sendJSON(map[string]any{"type": "off"})
			}
			m.remote.close()
		}
		m.addBlock("notice", "Nod", "Nod is off. This session stays in the terminal only.")
		return nil
	case "unlink":
		return m.remoteUnlink()
	case "":
		return m.remoteStart()
	case "pair":
		start := m.remoteStart()
		m.remote.showCode = true
		return start
	default:
		m.addBlock("notice", "Nod", "Use /remote-control, /remote-control pair, /remote-control off, or /remote-control unlink.")
		return nil
	}
}

// remoteStart turns Nod on: it dials the daemon's socket, starting
// `nod --ensure` when it is not listening yet, sends hello and ensure-link,
// and waits for the link reply that becomes the link card.
func (m *model) remoteStart() tea.Cmd {
	dir := nodStateDir()
	sock := filepath.Join(dir, "nod.sock")
	if m.remote == nil {
		m.remote = &remote{m: m, linkCh: make(chan remoteLink, 1)}
	}
	r := m.remote
	r.unlinking, r.cancelled = false, false
	return m.remoteOpen(sock, dir)
}

// remoteOpen connects this window to the link, and goes on from there.
func (m *model) remoteOpen(sock, dir string) tea.Cmd {
	r := m.remote
	if !r.connected() {
		// Stopping an older link, starting one and dialing it take seconds:
		// they run beside the work, never in the screen's loop.
		if r.starting {
			return nil
		}
		r.starting = true
		return func() tea.Msg {
			c, tok, reason := remoteConnect(sock, dir)
			return remoteStartedMsg{conn: c, token: tok, reason: reason}
		}
	}
	return m.remoteAskLink()
}

// remoteStartedMsg: the background start of /remote-control finished.
type remoteStartedMsg struct {
	conn   net.Conn
	token  string
	reason string
}

// remoteStarted takes the connection /remote-control made in the background.
func (m *model) remoteStarted(msg remoteStartedMsg) tea.Cmd {
	r := m.remote
	if r == nil {
		if msg.conn != nil {
			_ = msg.conn.Close()
		}
		return nil
	}
	r.starting = false
	if r.cancelled {
		r.cancelled = false
		if msg.conn != nil {
			_ = msg.conn.Close()
		}
		return nil
	}
	if msg.conn == nil {
		m.remoteFailed(msg.reason)
		return nil
	}
	if r.connected() {
		_ = msg.conn.Close()
	} else {
		r.attach(msg.conn, msg.token)
	}
	if r.unlinking {
		r.unlinking = false
		m.remoteHello()
		return m.remoteUnlink()
	}
	return m.remoteAskLink()
}

// remoteAskLink says hello and asks the daemon for the phone link card.
func (m *model) remoteAskLink() tea.Cmd {
	r := m.remote
	r.wanted, r.retries = true, 0
	m.remoteHello()
	// Drop any stale reply before asking for a fresh link.
	select {
	case <-r.linkCh:
	default:
	}
	r.sendJSON(map[string]any{"type": "ensure-link"})
	return r.waitLink()
}

// remoteConnect opens the bridge to the daemon in dir, first stopping one
// left by an older Mr. Code and starting it when none listens. reason is the
// plain line when it fails.
func remoteConnect(sock, dir string) (net.Conn, string, string) {
	if err := replaceOldNod(dir); err != nil {
		return nil, "", err.Error()
	}
	c, tok, err := remoteDial(dir)
	if err != nil {
		reason, ok := ensureNod(sock, dir)
		if !ok {
			return nil, "", reason
		}
		c, tok, err = remoteDial(dir)
	}
	if err != nil {
		return nil, "", "nod did not start"
	}
	return c, tok, ""
}

// attach makes c the live connection and mirrors everything afresh.
func (r *remote) attach(c net.Conn, tok string) {
	r.mu.Lock()
	r.conn = c
	r.token = tok
	r.mu.Unlock()
	r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
	r.mirrored, r.lastFingerprint, r.factsSig = false, 0, ""
	go r.readLoop(c)
}

// remoteHello tells the daemon which window and project this is, so it
// shows as its own session on the phone.
func (m *model) remoteHello() {
	r := m.remote
	project := "project"
	if m.root != "" {
		if base := filepath.Base(m.root); base != "" && base != "." && base != string(filepath.Separator) {
			project = base
		}
	}
	commands := make([]map[string]string, 0, len(slashCommands))
	for _, c := range slashCommands {
		commands = append(commands, map[string]string{"name": c.Name, "description": c.Description})
	}
	hello := map[string]any{"type": "hello", "project": project, "window": strconv.Itoa(os.Getpid()), "commands": commands}
	// On a loopback TCP transport (Windows without AF_UNIX) the first line
	// must carry the token from bridge.json; on the unix socket it is empty
	// and left out.
	if tok := r.token; tok != "" {
		hello["token"] = tok
	}
	r.sendJSON(hello)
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

// remoteShowLink prints the link card from the daemon's link reply.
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
	pair := m.remote != nil && m.remote.showCode
	if pair {
		m.remote.showCode = false
	}
	if !pair && msg.link.Paired && msg.link.URL != "" && msg.link.Mode != "missing" && msg.link.Mode != "funnel_failed" {
		// Already paired: one passing line in the footer, nothing in the chat.
		m.status = "On your phone · /remote-control off"
		return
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

// remoteCard is the first-pairing card: a QR for the phone camera, the
// address and the pairing code, or — when the phone cannot reach this
// computer yet — the one next step to fix it. A paired phone gets no card. width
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
			"On this computer only (not from a phone): " + local + " · code: " + link.Code,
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

	lines := []string{"Scan with your phone camera:"}
	if ok {
		lines = append(lines, qrSentinel)
		lines = append(lines, qrl...)
	} else {
		lines = append(lines, "Terminal too narrow for the QR — widen the window and type /remote-control again.")
	}
	lines = append(lines,
		"",
		"Or open: "+accentBold.Render(url),
		"Code: "+accentBold.Render(link.Code)+" · works once, "+strconv.Itoa(cmp.Or(link.ExpiresIn, 600)/60)+" minutes",
		"Add the page to your Home Screen, then type the code there.",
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
	if m.remote == nil {
		m.remote = &remote{m: m, linkCh: make(chan remoteLink, 1)}
	}
	r := m.remote
	if !r.connected() {
		// The phones are kept by the link, not by this window: it connects
		// for a moment to have them forgotten.
		r.unlinking = true
		dir := nodStateDir()
		return m.remoteOpen(filepath.Join(dir, "nod.sock"), dir)
	}
	r.wanted = false
	r.sendJSON(map[string]any{"type": "unlink"})
	return nil // said when the link answers that it is done
}

// remoteUnlinked handles the daemon's unlinked line: the bridge drops its
// connection and the session stays in the terminal.
func (m *model) remoteUnlinked(msg remoteUnlinkedMsg) {
	r := m.remote
	if r == nil {
		return
	}
	if msg.failed != "" {
		m.addBlock("notice", "Nod", "The phone is still linked: "+msg.failed)
		return
	}
	r.wanted = false
	r.close()
	m.addBlock("notice", "Nod", "The phone is unlinked. Type /remote-control to pair again.")
}

// remoteLost handles a socket the daemon closed while it was in use. While
// the link is wanted (a newer daemon took over, or it restarted) the window
// joins again by itself, quietly; Nod says it is off only when that fails.
func (m *model) remoteLost() tea.Cmd {
	r := m.remote
	if r == nil {
		return nil
	}
	r.askFor, r.askID, r.askOptions, r.askKey, r.askSig = nil, "", nil, nil, ""
	r.mirrored, r.lastFingerprint, r.factsSig = false, 0, ""
	if !r.wanted {
		m.addBlock("notice", "Nod", "Nod is off (connection closed). Mr. Code works as normal.")
		return nil
	}
	return r.rejoinAfter(0)
}

// rejoinAfter waits the try's pause, then connects in the background.
func (r *remote) rejoinAfter(try int) tea.Cmd {
	wait := remoteRejoinWaits[min(try, len(remoteRejoinWaits)-1)]
	dir := nodStateDir()
	sock := filepath.Join(dir, "nod.sock")
	return func() tea.Msg {
		time.Sleep(wait)
		c, tok, reason := remoteConnect(sock, dir)
		return remoteRejoinMsg{conn: c, token: tok, reason: reason}
	}
}

// remoteRejoined takes a connection made after the link dropped.
func (m *model) remoteRejoined(msg remoteRejoinMsg) tea.Cmd {
	r := m.remote
	if r == nil || !r.wanted || r.connected() {
		if msg.conn != nil {
			_ = msg.conn.Close()
		}
		return nil
	}
	if msg.conn == nil {
		r.retries++
		if r.retries < len(remoteRejoinWaits) {
			return r.rejoinAfter(r.retries)
		}
		r.wanted = false
		m.remoteFailed(msg.reason)
		return nil
	}
	r.retries = 0
	r.attach(msg.conn, msg.token)
	m.remoteHello()
	return nil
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
		return "the program NOD_BIN names is not there", false
	}
	// A test binary never launches a background daemon.
	if strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe") {
		return "nod is not running", false
	}
	cmd := exec.Command(bin, "nod-daemon", "--ensure", "--dir", dir)
	cmd.Env = append(os.Environ(), "NOD_DIR="+dir)
	said, err := os.CreateTemp("", "mrcode-nod-*")
	if err != nil {
		return "nod could not start: " + err.Error(), false
	}
	defer os.Remove(said.Name())
	defer said.Close()
	cmd.Stderr = said
	if err := cmd.Start(); err != nil {
		return "nod could not start: " + err.Error(), false
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	deadline := time.Now().Add(remoteDialWait)
	for time.Now().Before(deadline) {
		if c, _, err := remoteDial(dir); err == nil {
			_ = c.Close()
			return "", true
		}
		select {
		case <-ended:
			// It ended: with a link of another window there, or a reason.
			if c, _, err := remoteDial(dir); err == nil {
				_ = c.Close()
				return "", true
			}
			why, _ := os.ReadFile(said.Name())
			return strings.TrimSuffix("nod did not start: "+strings.Join(strings.Fields(string(why)), " "), ": "), false
		case <-time.After(remoteDialStep):
		}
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
