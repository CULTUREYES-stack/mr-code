package main

import (
	"bytes"
	"image"
	"image/png"
	"strconv"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A list the terminal shows reaches the phone as rows; a tap picks that row
// through the same code as Enter, and the list follows what is typed there.
func TestRemoteMenuReachesThePhoneAndATapPicks(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	picked := ""
	pick := func(name string) func(*model) tea.Cmd {
		return func(*model) tea.Cmd { picked = name; return nil }
	}
	h.m.openMenu("Theme", []menuItem{
		{label: "Dark", detail: "light text", pick: pick("dark"), current: true},
		{label: "Light", detail: "dark text", pick: pick("light")},
	})
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	rows, _ := ask["rows"].([]any)
	if ask["kind"] != "menu" || ask["title"] != "Theme" || len(rows) != 2 || ask["lasting"] != true {
		t.Fatalf("menu ask = %v", ask)
	}
	if first := rows[0].(map[string]any); first["label"] != "Dark" || first["current"] != true {
		t.Fatalf("first row = %v", first)
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:1"})
	if picked != "light" {
		t.Fatalf("picked = %q, want the tapped row", picked)
	}
}

// The plan card, which only showed as text before, reaches the phone with
// its choices; a tap answers it as the terminal's Enter does.
func TestRemotePlanCardReachesThePhoneAndATapAnswers(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.stateDir = t.TempDir()
	draftFor(t, h.m, sampleDraft)
	card, err := h.m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	h.m.specCard, h.m.draftReady = &card, true
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	rows, _ := ask["rows"].([]any)
	if ask["kind"] != "plan" || !strings.Contains(ask["question"].(string), "Approve this plan?") || len(rows) != len(h.m.planChoices()) {
		t.Fatalf("plan ask = %v", ask)
	}
	if text, _ := ask["text"].(string); !strings.Contains(text, "## Requirements") || !strings.Contains(text, card.Tasks[0].Check) || strings.Contains(text, ":** ") {
		t.Fatalf("plan text does not carry the blueprint: %q", text)
	}
	talk := -1
	for i, c := range h.m.planChoices() {
		if c == "talk" {
			talk = i
		}
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:" + strconv.Itoa(talk)})
	if h.m.planReviewOpen() || h.m.cardLeft != string(card.blueprint) {
		t.Fatal("Not yet, keep talking did not leave the card")
	}
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if closed := h.nod.waitSent("ask_closed", 1)[0]; closed["id"] != ask["id"] {
		t.Fatalf("ask_closed = %v, want the plan card closed on the phone", closed)
	}
}

// Status · Usage · State opened at the terminal shows on the phone; a tab
// tap switches it there too and Close closes both.
func TestRemoteInfoCardTabsAndClose(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.openInfo(0)
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "info" || ask["mono"] != true || ask["highlighted"] != "tab:0" {
		t.Fatalf("info ask = %v", ask)
	}
	id := ask["id"].(string)
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "tab:2"})
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if again := h.nod.waitSent("ask", 2)[1]; again["id"] != id || again["highlighted"] != "tab:2" || again["title"] != "State" {
		t.Fatalf("after the tab tap = %v, want the same card on its third tab", again)
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "key:esc"})
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if h.m.infoCard != nil {
		t.Fatal("Close did not close the card in the terminal")
	}
	h.nod.waitSent("ask_closed", 1)
}

// A connect step takes the typed words from the phone; a key field shows
// only dots and its value never goes back to the phone.
func TestRemoteConnectStepTakesTypedWords(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.runCommand("/connect")
	if h.m.connectionStep == 0 {
		t.Fatal("/connect did not open its first step")
	}
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "connect" || ask["field"] == nil {
		t.Fatalf("connect ask = %v", ask)
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "text:https://example.test/v1"})
	if h.m.connectionStep != 2 || h.m.connectionDraft.BaseURL != "https://example.test/v1" {
		t.Fatalf("step=%d draft=%q, want the address taken and the next step open", h.m.connectionStep, h.m.connectionDraft.BaseURL)
	}
}

// A line typed on the phone runs as the same line typed at the terminal: a
// command opens its card, it is not sent to the model as words.
func TestRemoteCommandRunsAsTyped(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.remoteMessage("/status", nil, "")
	if h.m.infoCard == nil || h.m.busy {
		t.Fatalf("infoCard=%v busy=%v, want /status opened as a card, not sent to the model", h.m.infoCard, h.m.busy)
	}
	hello := h.nod.sent("hello")
	if len(hello) == 0 {
		t.Fatal("no hello sent")
	}
	cmds, _ := hello[0]["commands"].([]any)
	found := false
	for _, c := range cmds {
		if c.(map[string]any)["name"] == "status" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hello commands = %v, want the window's commands for the phone", cmds)
	}
}

// A picture from the phone is kept as a pasted one is and named in the
// message.
func TestRemotePictureGoesWithTheMessage(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	withModel(t, h.m)
	h.m.busy = true
	h.m.remoteMessage("what is this", buf.Bytes(), "shot.png")
	if len(h.m.queued) != 1 || !imageToken.MatchString(h.m.queued[0]) || !strings.Contains(h.m.queued[0], "what is this") {
		t.Fatalf("queued = %v, want the picture named with the words", h.m.queued)
	}
}

// withModel gives the phone test window a model, so a message is sent as
// it would be at the terminal.
func withModel(t *testing.T, m *model) {
	t.Helper()
	client, err := openai.New(openai.Config{BaseURL: "https://example.test/v1", Model: "test-model", APIKey: "x"})
	if err != nil {
		t.Fatal(err)
	}
	m.client, m.modelName, m.baseURL = client, "test-model", "https://example.test/v1"
}

// A list the owner opens wins over a plan that waits behind it, as on the
// terminal; the plan comes back to the phone when the list closes.
func TestRemoteOpenListWinsOverAWaitingPlan(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.stateDir = t.TempDir()
	draftFor(t, h.m, sampleDraft)
	card, err := h.m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	h.m.specCard, h.m.draftReady, h.m.specReview = &card, true, false
	h.m.runCommand("/theme")
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if ask := h.nod.waitSent("ask", 1)[0]; ask["kind"] != "menu" {
		t.Fatalf("ask kind = %v, want the open list over the waiting plan", ask["kind"])
	}
	h.m.menu = nil
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if ask := h.nod.waitSent("ask", 2)[1]; ask["kind"] != "plan" {
		t.Fatalf("ask kind = %v, want the plan back once the list closed", ask["kind"])
	}
}

// /model on the phone: the providers come as rows; a tap goes on exactly
// as Enter on that provider does at the terminal.
func TestRemoteModelPickerProviderTap(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.runCommand("/model")
	if h.m.modelPickerStage != 1 {
		t.Fatalf("/model opened stage %d", h.m.modelPickerStage)
	}
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	rows, _ := ask["rows"].([]any)
	if ask["kind"] != "picker" || len(rows) != len(pickerProviders) {
		t.Fatalf("picker ask = %v", ask)
	}
	// Out of range is ignored, not a crash.
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:999"})
	if h.m.modelPickerStage != 1 {
		t.Fatal("an out-of-range tap moved the picker")
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:1"})
	if h.m.modelPickerStage == 1 {
		t.Fatal("the provider tap did nothing")
	}
}

// /btw shows the side chat on the phone with a box to ask in; Close closes it.
func TestRemoteSideChatShowsAndCloses(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	withModel(t, h.m)
	h.m.runCommand("/btw")
	if h.m.side == nil {
		t.Fatal("/btw opened no side chat")
	}
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "side" || ask["field"] == nil {
		t.Fatalf("side ask = %v", ask)
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "key:esc"})
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if h.m.side != nil {
		t.Fatal("Close did not close the side chat")
	}
	h.nod.waitSent("ask_closed", 1)
}

// A whole plan reaches the phone up to a size; past it, a line says the
// rest is in the terminal.
func TestRemoteScreenTextSaysWhenCut(t *testing.T) {
	short := strings.Repeat("a", 100)
	if remoteScreenText(short) != short {
		t.Fatal("short text changed")
	}
	long := remoteScreenText(strings.Repeat("é", remoteScreenMax))
	if len(long) > remoteScreenMax+100 || !strings.HasSuffix(long, "the rest is in the terminal)") {
		t.Fatalf("long text = %d bytes, ends %q", len(long), long[len(long)-40:])
	}
}

// The phone gets the facts behind Mr. Code's header and footer (not their
// terminal text) to draw its own way, and a plan put away shows as waiting.
func TestRemoteFactsReachThePhone(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.nod.waitSent("facts", 1) // sent on connecting
	withModel(t, h.m)
	h.m.stateDir = t.TempDir()
	h.m.apiStatus, h.m.permissionMode = "Connected", "trusted"
	h.m.busy, h.m.turnStarted = true, time.Now().Add(-5*time.Second)
	sent := len(h.nod.sent("facts"))
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	f := h.nod.waitSent("facts", sent+1)[sent]
	conn, _ := f["connection"].(map[string]any)
	act, _ := f["activity"].(map[string]any)
	if conn["text"] != "Connected" || conn["tone"] != "ok" || f["model"] != "test-model" || f["permission"] != "Trusted" {
		t.Fatalf("facts = %v", f)
	}
	if act == nil || act["since"] == nil || strings.Contains(act["text"].(string), "\x1b") {
		t.Fatalf("activity = %v, want plain words and when it started", act)
	}
	if _, ok := f["planWaiting"]; ok {
		t.Fatal("planWaiting with no plan")
	}

	h.m.busy = false
	draftFor(t, h.m, sampleDraft)
	card, err := h.m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	// A ready plan the phone shows as a card is not "waiting" as well.
	h.m.specCard, h.m.draftReady, h.m.specReview = &card, true, false
	sent = len(h.nod.sent("facts"))
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if again := h.nod.waitSent("facts", sent+1)[sent]; again["planWaiting"] != nil {
		t.Fatalf("facts = %v, want no Review button beside the plan card", again)
	}
	// Put away, it waits; Review (/plan review) brings the card back, and a
	// tap on it answers in the window.
	h.m.leaveCard()
	sent = len(h.nod.sent("facts"))
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	if again := h.nod.waitSent("facts", sent+1)[sent]; again["planWaiting"] != true {
		t.Fatalf("facts = %v, want the put-away plan waiting", again)
	}
	asks := len(h.nod.sent("ask"))
	sent = len(h.nod.sent("facts"))
	h.m.remoteMessage("/plan review", nil, "")
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", asks+1)[asks]
	if ask["kind"] != "plan" || !h.m.planReviewOpen() {
		t.Fatalf("after Review: ask %v, open %v", ask["kind"], h.m.planReviewOpen())
	}
	if again := h.nod.waitSent("facts", sent+1)[sent]; again["planWaiting"] != nil {
		t.Fatalf("facts = %v, want Review gone once the card is back", again)
	}
	talk := -1
	for i, c := range h.m.planChoices() {
		if c == "talk" {
			talk = i
		}
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:" + strconv.Itoa(talk)})
	if h.m.planReviewOpen() || h.m.cardLeft != string(card.blueprint) {
		t.Fatal("the tap on the phone did not answer the card in the window")
	}
}

// While Mr. Code works, the facts do not change every second: the phone
// counts the clock from when it started.
func TestRemoteFactsStayStillWhileWorking(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.nod.waitSent("facts", 1)
	withModel(t, h.m)
	h.m.busy, h.m.turnStarted, h.m.phaseStarted = true, time.Now().Add(-5*time.Second), time.Now().Add(-5*time.Second)
	before := len(h.nod.sent("facts"))
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	h.nod.waitSent("facts", before+1)
	sent := len(h.nod.sent("facts"))
	time.Sleep(1100 * time.Millisecond)
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	time.Sleep(100 * time.Millisecond)
	if got := len(h.nod.sent("facts")); got != sent {
		t.Fatalf("%d more facts after a second of the same work", got-sent)
	}
}

// /status on the phone is rows to draw, each value with its meaning.
func TestRemoteInfoCardIsRows(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	withModel(t, h.m)
	h.m.apiStatus = "Connected"
	asks := len(h.nod.sent("ask"))
	h.m.openInfo(0)
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", asks+1)[asks]
	rows, _ := ask["table"].([]any)
	if ask["kind"] != "info" || len(rows) == 0 {
		t.Fatalf("ask = %v", ask)
	}
	first := rows[0].(map[string]any)
	if first["label"] != "Mr. Code" {
		t.Fatalf("first row = %v", first)
	}
	found := false
	for _, r := range rows {
		row := r.(map[string]any)
		if row["label"] == "API" {
			seg := row["value"].([]any)[0].([]any)[0].(map[string]any)
			found = strings.Contains(seg["t"].(string), "Connected")
		}
	}
	if !found {
		t.Fatalf("no API row with Connected: %v", rows)
	}
}

// A coloured line keeps each piece's meaning, whatever the colour codes.
func TestStyledLineKeepsMeaning(t *testing.T) {
	m := &model{}
	m.applyTheme("light")
	defer m.applyTheme("dark")
	segs := styledLine("\x1b[38;2;26;127;55m● ok\x1b[0m plain \x1b[1;38;2;207;34;46mbad\x1b[m", m.colourRoles())
	want := []remoteSeg{{T: "● ok", R: "ok"}, {T: " plain "}, {T: "bad", R: "bad", B: true}}
	if len(segs) != len(want) {
		t.Fatalf("segs = %+v", segs)
	}
	for i := range want {
		if segs[i] != want[i] {
			t.Fatalf("seg %d = %+v, want %+v", i, segs[i], want[i])
		}
	}
}

// The phone's facts say what the terminal's header and footer say, state
// by state: every fact's words are on the terminal's screen.
func TestRemoteFactsMatchTheTerminal(t *testing.T) {
	states := map[string]func(m *model){
		"idle":         func(m *model) {},
		"thinking":     func(m *model) { m.busy, m.status, m.turnStarted = true, "Waiting for model · Esc cancels", time.Now() },
		"running tool": func(m *model) { m.busy, m.status, m.turnStarted = true, "Running shell · Esc cancels", time.Now() },
		"stopped":      func(m *model) { m.turnStopped = true },
		"update":       func(m *model) { m.updateVersion = "9.9.9" },
		"notice":       func(m *model) { m.status = "Draft returned from your editor · Enter sends" },
		"no model":     func(m *model) { m.modelName = "" },
		"plan review": func(m *model) {
			draftFor(t, m, sampleDraft)
			card, err := m.buildSpecCard()
			if err != nil {
				t.Fatal(err)
			}
			m.specCard, m.draftReady, m.specReview = &card, true, true
		},
	}
	for name, set := range states {
		base := testModel()
		m := &base
		withModel(t, m)
		m.stateDir = t.TempDir()
		m.apiStatus, m.permissionMode = "Connected", "trusted"
		m.contextLimits = map[string]int{m.modelName: 100000}
		m.lastPromptTokens = 12000
		m.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
		set(m)
		f := m.remoteFacts()
		view := ansi.Strip(m.View())
		if f.Connection.Text == "" || f.Permission == "" || (f.Model == "") != (name == "no model") ||
			(name == "thinking" || name == "running tool") && f.Activity == nil || name == "notice" && f.Notice == nil {
			t.Errorf("%s: the phone is told too little: %+v", name, f)
		}
		words := []string{f.Connection.Text, f.Permission, f.Model}
		if f.Activity != nil {
			words = append(words, f.Activity.Text)
		}
		if f.Context != nil {
			words = append(words, f.Context.Text)
		}
		if f.Notice != nil {
			words = append(words, f.Notice.Text)
		}
		for _, w := range words {
			if w != "" && !strings.Contains(view, w) {
				t.Errorf("%s: the phone says %q, the terminal does not:\n%s", name, w, view)
			}
		}
		if f.Notice != nil && keyHint.MatchString(f.Notice.Text) {
			t.Errorf("%s: the phone's notice names a key: %q", name, f.Notice.Text)
		}
	}
}

// The phone shows Bedrock's Regions as the terminal does, with the box to
// find or type one, and then the box for the key.
func TestPhoneChoosesABedrockRegion(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	made := testModel()
	m := &made
	m.stateDir = t.TempDir()
	m.startConnection("bedrock", true)
	_, ask := m.remoteScreen()
	if len(ask.Rows) != len(bedrockRegions) || ask.Field == nil || ask.Rows[0].Label != "us-east-1" {
		t.Fatalf("the phone shows %d Regions", len(ask.Rows))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if _, ask = m.remoteScreen(); ask.Kind != "connect" || ask.Field == nil || !ask.Field.Secret {
		t.Fatalf("the phone does not ask for the key: %+v", ask)
	}
}
