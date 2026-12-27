package web_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
	"github.com/CULTUREYES-stack/mr-code/internal/nod/web"
)

// readFS reads one embedded file as a string.
func readFS(t *testing.T, name string) string {
	t.Helper()
	data, err := fs.ReadFile(web.FS(), name)
	if err != nil {
		t.Fatalf("embedded web app lacks %s: %v", name, err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

// stripTags removes HTML tags, leaving the visible text (the words a person
// reads), so a sentence split by an inline <code> chip still reads whole.
func stripTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func TestEmbeddedFilesArePresent(t *testing.T) {
	fsys := web.FS()
	for _, name := range []string{
		"index.html", "app.css", "app.js", "manifest.webmanifest",
		"icons/icon-192.png", "icons/icon-512.png",
		"icons/icon-maskable-512.png", "icons/apple-touch-icon.png",
		"icons/cultureyes-mark-96.png",
		"fonts/instrument-sans.woff2", "fonts/geist-mono.woff2",
	} {
		fi, err := fs.Stat(fsys, name)
		if err != nil {
			t.Fatalf("embedded web app lacks %s: %v", name, err)
		}
		if fi.Size() == 0 {
			t.Fatalf("embedded %s is empty", name)
		}
	}
}

// The two self-hosted typefaces are real WOFF2 files embedded with the app;
// the phone never contacts Google.
func TestEmbeddedFontsAreWOFF2(t *testing.T) {
	magic := []byte("wOF2")
	for _, name := range []string{
		"fonts/instrument-sans.woff2",
		"fonts/geist-mono.woff2",
	} {
		data, err := fs.ReadFile(web.FS(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !bytes.HasPrefix(data, magic) {
			t.Fatalf("%s does not start with the WOFF2 signature wOF2", name)
		}
		if len(data) < 1024 {
			t.Fatalf("%s is only %d bytes, too small to be a real woff2", name, len(data))
		}
	}
}

func TestEmbeddedIconsAreValidPNGs(t *testing.T) {
	sig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	for name, want := range map[string]int{
		"icons/icon-192.png":           192,
		"icons/icon-512.png":           512,
		"icons/icon-maskable-512.png":  512,
		"icons/apple-touch-icon.png":   180,
		"icons/cultureyes-mark-96.png": 96,
	} {
		data, err := fs.ReadFile(web.FS(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !bytes.HasPrefix(data, sig) {
			t.Fatalf("%s does not start with the PNG signature", name)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s is not a decodable PNG: %v", name, err)
		}
		if cfg.Width != want || cfg.Height != want {
			t.Fatalf("%s is %dx%d, want %dx%d", name, cfg.Width, cfg.Height, want, want)
		}
	}

	// The iOS home-screen icon must be opaque: iOS fills any transparency
	// with black, and the CULTUREYES icon is a white field.
	data, err := fs.ReadFile(web.FS(), "icons/apple-touch-icon.png")
	if err != nil {
		t.Fatalf("read apple-touch-icon: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("apple-touch-icon is not a decodable PNG: %v", err)
	}
	b := img.Bounds()
	rgba := image.NewNRGBA(b)
	draw.Draw(rgba, b, img, b.Min, draw.Src)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if a := rgba.NRGBAAt(x, y).A; a != 255 {
				t.Fatalf("apple-touch-icon pixel (%d,%d) has alpha %d, want 255 (opaque)", x, y, a)
			}
		}
	}
}

func TestEmbeddedManifest(t *testing.T) {
	var m struct {
		Name            string `json:"name"`
		ShortName       string `json:"short_name"`
		Display         string `json:"display"`
		ThemeColor      string `json:"theme_color"`
		BackgroundColor string `json:"background_color"`
		StartURL        string `json:"start_url"`
		Icons           []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Type    string `json:"type"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	raw := readFS(t, "manifest.webmanifest")
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if m.Name != "Nod" || m.ShortName != "Nod" {
		t.Fatalf("manifest name = %q / %q, want Nod", m.Name, m.ShortName)
	}
	if m.Display != "standalone" {
		t.Fatalf("manifest display = %q, want standalone", m.Display)
	}
	if m.ThemeColor != "#FCFBFD" || m.BackgroundColor != "#FCFBFD" {
		t.Fatalf("manifest colours = %q / %q, want #FCFBFD", m.ThemeColor, m.BackgroundColor)
	}
	if m.StartURL != "/" {
		t.Fatalf("manifest start_url = %q, want /", m.StartURL)
	}
	if len(m.Icons) != 4 {
		t.Fatalf("manifest icons = %d, want 4 (192, 512, maskable 512, apple-touch 180)", len(m.Icons))
	}
	wantIcons := []struct{ src, sizes, purpose string }{
		{"/icons/icon-192.png", "192x192", "any"},
		{"/icons/icon-512.png", "512x512", "any"},
		{"/icons/icon-maskable-512.png", "512x512", "maskable"},
		{"/icons/apple-touch-icon.png", "180x180", "any"},
	}
	for i, want := range wantIcons {
		ic := m.Icons[i]
		if ic.Src != want.src || ic.Sizes != want.sizes {
			t.Errorf("manifest icon %d = %s %s, want %s %s", i, ic.Src, ic.Sizes, want.src, want.sizes)
		}
		if ic.Type != "image/png" {
			t.Errorf("manifest icon %s type = %q, want image/png", ic.Src, ic.Type)
		}
		if ic.Purpose != want.purpose {
			t.Errorf("manifest icon %s purpose = %q, want %q", ic.Src, ic.Purpose, want.purpose)
		}
	}
}

func TestIndexHeadAndShell(t *testing.T) {
	html := readFS(t, "index.html")
	for _, want := range []string{
		`<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">`,
		`<meta name="theme-color" content="#FCFBFD">`,
		`<meta name="color-scheme" content="light">`,
		`<meta name="apple-mobile-web-app-status-bar-style" content="default">`,
		`<link rel="preload" href="/fonts/instrument-sans.woff2" as="font" type="font/woff2" crossorigin>`,
		`<link rel="preload" href="/fonts/geist-mono.woff2" as="font" type="font/woff2" crossorigin>`,
		`<link rel="manifest" href="/manifest.webmanifest">`,
		`<link rel="apple-touch-icon" href="/icons/apple-touch-icon.png">`,
		`<link rel="icon" type="image/png" href="/icons/icon-192.png">`,
		`<link rel="stylesheet" href="/app.css">`,
		`<script src="/app.js" defer></script>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html lacks %s", want)
		}
	}
}

// The copy checks read every embedded text asset together, so a line that
// lives in app.js (the dynamic states) or in index.html (the static shells)
// is found wherever it is embedded.
func TestScreensCopyIsInTheEmbeddedAssets(t *testing.T) {
	html := readFS(t, "index.html")
	js := readFS(t, "app.js")
	css := readFS(t, "app.css")
	// The copy checks look at what a person reads: the HTML is stripped of
	// its tags so a <code> chip inside a sentence keeps the sentence whole.
	all := stripTags(html) + "\n" + js + "\n" + css

	screens := map[string][]string{
		"S1 pair": {
			`Nod`,
			"Pair this phone with Mr. Code",
			"1. In your terminal, type: /remote-control",
			"2. Type the 6-digit code it shows",
			"Pairing…",
			"That code didn't match. Check the 6 digits in your terminal.",
			"That code has expired. Type /remote-control again in your terminal for a new one.",
			"Too many tries. Wait 60 seconds and try again.",
			"Can't reach your computer. Check that Mr. Code is still open with /remote-control on and your phone has internet.",
			"This phone was unlinked from Mr. Code. Type /remote-control in your terminal to pair again.",
		},
		"S2 session": {
			"Connecting to Mr. Code…",
			"Nothing here yet. Type a message below to talk to Mr. Code.",
			"No plan open",
			"Message Mr. Code…",
			"Mr. Code is working. Your message will be queued.",
			"Phone link lost — reconnecting…",
			"Reconnecting…",
			"Ready",
			"Working",
			"Waiting for you",
			"Connecting…",
			"Phone link lost",
		},
		"S3 approval": {
			"Mr. Code needs your answer",
			"Go ahead?",
			"can be undone",
			"only reads",
			"⚠ cannot be undone",
			"Yes, once",
			"No, and tell Mr. Code what to do instead",
			"This step cannot be undone.",
			"You can also answer in your terminal.",
			"Sending…",
			"You answered from your phone: ",
			"Answered at the terminal",
			"This was already answered.",
			"This request is old — answer it in your terminal.",
			"Couldn't send your answer. It is still waiting — check your terminal.",
		},
		"S4 question": {
			"Mr. Code asks",
			"Or type another answer…",
			"Send answer",
			"You can also answer in your terminal.",
		},
		"S5 secret": {
			"A key is needed",
			"Only dots show. It goes straight to Mr. Code on your computer and the commands that run there use it. It is never shown or sent to the model, and is kept only in the project's .env, if the app needs it.",
			"Paste the key here",
			"Use this key",
			"You can also type it in your terminal.",
		},
		"S6 ended": {
			"Mr. Code was closed at the terminal.",
			"Your conversation is saved there. Start Mr. Code again and type /remote-control to pick up where you left off.",
			"Try again",
			"Looking for Mr. Code…",
			"Still closed. Start Mr. Code and type /remote-control in your project folder.",
			"Can't reach your computer.",
		},
	}
	for screen, words := range screens {
		for _, w := range words {
			if !strings.Contains(all, w) {
				t.Errorf("%s: embedded assets lack %q", screen, w)
			}
		}
	}

	// The stylesheet carries the CULTUREYES light palette and the
	// reduced-motion rule.
	for _, want := range []string{
		"#FCFBFD", "#F5F4F9", "#FFFFFF", "#0B0C14", "#5F6168",
		"#1494FA", "#4161FB", "#8531FC", "#1A7F37", "#CF222E",
		"#EDEEF7", "#ECEBF5", "#F1E9FE", "#6A1FD6", "#F3F3F6", "#E3E1EC",
		"prefers-reduced-motion", "safe-area-inset-bottom", "min-height: 48px",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}

	// The self-hosted typefaces: two @font-face blocks with swap, the
	// variable weight ranges and the approved fallbacks.
	for _, want := range []string{
		`font-family: "Instrument Sans"`,
		`url("/fonts/instrument-sans.woff2")`,
		`font-family: "Geist Mono"`,
		`url("/fonts/geist-mono.woff2")`,
		"font-weight: 400 700",
		"font-weight: 400 600",
		"font-display: swap",
		`sans-serif`,
		`monospace`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks font rule %q", want)
		}
	}

	// None of the retired dark palette or the warm-graphite direction
	// remains in any served text asset.
	manifest := readFS(t, "manifest.webmanifest")
	allAssets := html + "\n" + js + "\n" + css + "\n" + manifest
	// (#3FB950 is no longer retired: the approved S3 design uses it for the
	// added lines inside the ink body block, alongside #F47067 for removed.)
	for _, retired := range []string{
		"#0E1116", "#4C8DF6", "#161B22", "#1C2430", "#2A313C", "#E6EDF3",
		"#8B949E", "#E3B341", "#F85149",
		"#12110F", "#F2B24C", "#1A1815", "#221F1B",
	} {
		if strings.Contains(strings.ToUpper(allAssets), retired) {
			t.Errorf("a served web asset still contains retired colour %s", retired)
		}
	}

	// The retired phone-only wording is gone from every served text asset
	// (the phone now shows Mr. Code's own card: its plain tag, its where
	// line, its body and every one of its options; the secret card shows the
	// key's name, the why text and the terminal's own note).
	for _, retired := range []string{
		"More choices are in your terminal.",
		"Can be undone · /undo takes it back",
		"moreChoices",
		"data-more",
		"Type this at the terminal",
		"Mr. Code needs something secret (a password, token or key). For your safety it is never sent to the phone. Type it in your terminal.",
		"Nothing to type here — the phone only lets you know.",
	} {
		if strings.Contains(all, retired) {
			t.Errorf("a served web asset still carries retired S3 wording %q", retired)
		}
	}

	// S1 has six numeric digit boxes; S5 takes the key in a hidden field.
	if got := strings.Count(html, `inputmode="numeric"`); got != 6 {
		t.Errorf("index.html has %d numeric digit inputs, want 6", got)
	}
	secretTpl := html[strings.Index(html, `id="tpl-secret"`):]
	secretTpl = secretTpl[:strings.Index(secretTpl, "</template>")]
	if !strings.Contains(secretTpl, `type="password"`) || !strings.Contains(secretTpl, `autocomplete="off"`) {
		t.Errorf("the secret card's key field is not a hidden, non-remembered field")
	}
}

// S1 Pair and S6 Closed share the CULTUREYES brand row (the C✓ mark beside
// the 2rem wordmark), the code chip inside the exact sentence, the white
// digit boxes and the gradient Pair / Try again buttons.
func TestPairAndEndedMarkupAndStyles(t *testing.T) {
	html := readFS(t, "index.html")
	css := readFS(t, "app.css")

	// The C✓ mark sits beside the wordmark on S1 and S6, and on S2 (header
	// and empty invitation), so four images in all.
	if got := strings.Count(html, `src="/icons/cultureyes-mark-96.png"`); got != 4 {
		t.Errorf("index.html has %d C✓ mark images, want 4 (S1, S2 header, S2 empty, S6)", got)
	}
	if !strings.Contains(html, `width="36" height="36" alt=""`) {
		t.Errorf("S1 mark is not the 36px image")
	}
	if !strings.Contains(html, `width="44" height="44" alt=""`) {
		t.Errorf("S6 mark is not the 44px image")
	}
	for _, want := range []string{
		`<span class="wordmark">Nod</span>`,
		`<code>/remote-control</code>`,
		`autocomplete="one-time-code"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %s", want)
		}
	}

	// The visible text of the S1 step and the S6 subline keeps the exact
	// sentence, with the command inside the same sentence.
	visible := stripTags(html)
	for _, want := range []string{
		"1. In your terminal, type: /remote-control",
		"2. Type the 6-digit code it shows",
		"Your conversation is saved there. Start Mr. Code again and type /remote-control to pick up where you left off.",
	} {
		if !strings.Contains(visible, want) {
			t.Errorf("visible index.html text lacks the exact sentence %q", want)
		}
	}

	// The stylesheet: white digit boxes that grow with text, the gradient
	// primary button, the violet unlinked line and the S1/S6 type scale.
	for _, want := range []string{
		"min-height: 56px",
		"caret-color: #4161FB",
		"linear-gradient(135deg, #1494FA 0%, #4161FB 50%, #8531FC 100%)",
		"#6A1FD6",
		"#F1E9FE",
		"#ECEBF5",
		"letter-spacing: -0.035em",
		"font-size: 1.75rem",
		"font-size: 1.85rem",
		"font-size: 1.6rem",
		"max-width: 20rem",
		"border-radius: 14px",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
}

// S2 Session: the white header block (24px C✓ mark + Nod beside the status
// pill, then project + task line), the transcript flowing from the top, the
// quiet bubbles and gradient thread-mark, the tool trace, the composer, the
// tappable link-lost banner, the empty invitation and the New message pill.
func TestSessionMarkupAndStyles(t *testing.T) {
	html := readFS(t, "index.html")
	css := readFS(t, "app.css")
	js := readFS(t, "app.js")

	// The sidebar is the sessions list only: no plan or Status tabs there.
	for _, gone := range []string{`id="session-detail"`, `data-info=`, "/api/info"} {
		if strings.Contains(html, gone) || strings.Contains(js, gone) {
			t.Errorf("the sidebar still has %q", gone)
		}
	}
	// Mr. Code's header and footer are facts the page draws its own way, the
	// clock counts on the phone, and Review sends /plan review.
	for _, want := range []string{"function renderFacts(f)", "snap.facts", "facts.planWaiting", "'/plan review'", "'data-since'", "factsTable(ask.table)", "snap.type === 'beat'", "'data-command'"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	for _, want := range []string{".activity--warn", ".mc-chip--bad", ".facts-table", ".mc-r-ok", "prefers-reduced-motion", ".screen__row { flex: 0 0 auto;"} {
		if !strings.Contains(strings.ReplaceAll(css, "\n  ", " "), want) {
			t.Errorf("app.css lacks %q", want)
		}
	}

	// --- Header markup ---
	sessStart := strings.Index(html, `id="screen-session"`)
	if sessStart < 0 {
		t.Fatal("index.html lacks the session screen")
	}
	sess := html[sessStart:]
	if end := strings.Index(sess, "</section>"); end > 0 {
		sess = sess[:end]
	}
	for _, want := range []string{
		`id="session-mark"`,
		`src="/icons/cultureyes-mark-96.png" width="24" height="24" alt=""`,
		`<span class="wordmark wordmark--session">Nod</span>`,
		`id="status-pill"`,
		`id="status-pill-text"`,
		`id="project-name"`,
		`id="task-line"`,
		`id="new-message"`,
		`>New message ↓</button>`,
		`id="perm-badge"`,
		`id="activity-text"`,
		`id="mc-chips"`,
		`id="plan-review"`,
	} {
		if !strings.Contains(sess, want) {
			t.Errorf("S2 markup lacks %s", want)
		}
	}

	// --- Link-lost banner is a button with the approved visible words and aria label ---
	banner := `<button type="button" id="link-banner" class="banner" hidden aria-label="Phone link lost — reconnecting… Tap to try again now">Phone link lost — reconnecting…</button>`
	if !strings.Contains(html, banner) {
		t.Errorf("index.html lacks the link-lost banner button exactly as approved")
	}
	if strings.Contains(html, `<div id="link-banner"`) {
		t.Errorf("the link-lost banner is still a div")
	}

	// --- Empty state: soft C✓ mark above the exact sentence ---
	emptyStart := strings.Index(html, `id="empty-state"`)
	if emptyStart < 0 {
		t.Fatal("index.html lacks #empty-state")
	}
	empty := html[emptyStart:]
	if end := strings.Index(empty, "</div>"); end > 0 {
		empty = empty[:end+6]
	}
	for _, want := range []string{
		`src="/icons/cultureyes-mark-96.png" width="40" height="40" alt=""`,
		`Nothing here yet. Type a message below to talk to Mr. Code.`,
	} {
		if !strings.Contains(empty, want) {
			t.Errorf("#empty-state lacks %s", want)
		}
	}

	// --- Transcript flows from the top: no margin-top: auto ---
	if strings.Contains(css, "margin-top: auto") {
		t.Errorf("app.css still pins the transcript to the bottom with margin-top: auto")
	}

	// --- Transcript rows ---
	for _, want := range []string{
		`.msg--user`,
		`background: #F3F3F6`,
		`border-radius: 16px 16px 6px 16px`,
		`max-width: 85%`,
		`.msg--assistant::before`,
		`linear-gradient(180deg, #1494FA, #4161FB, #8531FC)`,
		`.msg__caret`,
		`width: 2px`,
		`background: #4161FB`,
		`.msg__meta--tick { font-weight: 700; color: #1A7F37; }`,
		`.toolrow--running { color: #4161FB; }`,
		`.toolrow--done { color: #1A7F37; }`,
		`.toolrow--failed { color: #CF222E; }`,
		`.toolrow--declined { color: #CF222E; }`,
		`.toolrow--interrupted { color: #5F6168; }`,
		`border-left: 1px solid rgba(11, 12, 20, 0.10)`,
		`.toolrow__dot`,
		`.toolrow__title`,
		`.toolrow__state`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}

	// --- Header, pill and mark states ---
	for _, want := range []string{
		`.brand-mark--working`,
		`@keyframes mark-breathe`,
		`.brand-mark--dim`,
		`opacity: 0.4`,
		`.pill--ready { color: #1A7F37; background: rgba(26, 127, 55, 0.08); border-color: rgba(26, 127, 55, 0.28); }`,
		`.pill--working { color: #4161FB; background: rgba(65, 97, 251, 0.08); border-color: rgba(65, 97, 251, 0.30); }`,
		`.pill--waiting { color: #6A1FD6; background: #F1E9FE; border-color: rgba(106, 31, 214, 0.25); }`,
		`.pill--connecting { color: #5F6168; background: #F5F4F9; border-color: rgba(11, 12, 20, 0.10); }`,
		`.pill--lost { color: #CF222E; background: rgba(207, 34, 46, 0.07); border-color: rgba(207, 34, 46, 0.30); }`,
		`font-size: 0.875rem`,
		`letter-spacing: -0.015em`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}

	// --- Composer, banner button and New message pill ---
	for _, want := range []string{
		`border-radius: 16px`,
		`min-height: 48px`,
		`border-color: #4161FB`,
		`background: linear-gradient(135deg, #4161FB, #8531FC)`,
		`.send-btn:disabled`,
		`color: #6A1FD6`,
		`.new-message`,
		`border: 1px solid rgba(11, 12, 20, 0.10)`,
		`box-shadow: 0 6px 16px -8px rgba(11, 12, 20, 0.18)`,
		`border-bottom: 1px solid rgba(207, 34, 46, 0.30)`,
		`color: #CF222E`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}

	// --- Reduced motion covers the mark breathing and the caret ---
	rm := css[strings.Index(css, "prefers-reduced-motion: reduce"):]
	if !strings.Contains(rm, ".brand-mark--working") || !strings.Contains(rm, ".msg__caret") {
		t.Errorf("the prefers-reduced-motion block does not cover the mark breathing and the caret")
	}

	// --- app.js wiring ---
	for _, want := range []string{
		`'visibilitychange'`,
		`'pageshow'`,
		`$('new-message')`,
		`newMessageBtn.addEventListener('click'`,
		`linkBanner.addEventListener('click'`,
		`retryNow`,
		`toolrow--`,
		`toolrow__dot`,
		`toolrow__state`,
		`brand-mark--working`,
		`brand-mark--dim`,
		`setNewMessage(true)`,
		`scrollToBottom`,
		`probeSession`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// The visible words of the banner and the pill live in the markup (static).
	if got := strings.Count(html, "Phone link lost — reconnecting…"); got < 2 {
		t.Errorf("index.html has %d copies of the banner words, want the visible text and the aria-label", got)
	}
}

// S3/S4/S5: white sheets with a grab handle, stacked header, screen-reader
// summary, ink prompt block with the gradient rail (red for irreversible),
// radio + "default" mark on the highlighted choice, caption block, quiet OK
// on S5 and the expired note above the controls.
func TestSheetMarkupStylesAndSummaries(t *testing.T) {
	html := readFS(t, "index.html")
	css := readFS(t, "app.css")
	js := readFS(t, "app.js")

	tpl := func(id string) string {
		start := strings.Index(html, `id="`+id+`"`)
		if start < 0 {
			t.Fatalf("index.html lacks %s", id)
		}
		rest := html[start:]
		end := strings.Index(rest, "</template>")
		if end < 0 {
			t.Fatalf("%s is not closed", id)
		}
		return rest[:end]
	}
	approve := tpl("tpl-approve")
	question := tpl("tpl-question")
	secret := tpl("tpl-secret")

	// --- Grab handle and dialog wiring on all three sheets ---
	for name, s := range map[string]string{"approve": approve, "question": question, "secret": secret} {
		if !strings.Contains(s, `<div class="grab" aria-hidden="true"></div>`) {
			t.Errorf("%s sheet lacks the grab handle", name)
		}
		if !strings.Contains(s, `role="dialog"`) || !strings.Contains(s, `aria-modal="false"`) {
			t.Errorf("%s sheet is not a dialog with aria-modal=false", name)
		}
		if !strings.Contains(s, `aria-describedby="sr-`+name+`"`) {
			t.Errorf("%s sheet lacks aria-describedby pointing at sr-%s", name, name)
		}
		if !strings.Contains(s, `<p class="sr-summary" id="sr-`+name+`"></p>`) {
			t.Errorf("%s sheet lacks the visible-to-AT summary <p class=sr-summary id=sr-%s>", name, name)
		}
		if strings.Contains(s, `class="sr-summary" id="sr-`+name+`" hidden`) {
			t.Errorf("%s summary carries the hidden attribute (would leave the a11y tree)", name)
		}
		if !strings.Contains(s, `class="chip" data-chip`) {
			t.Errorf("%s sheet lacks the project chip", name)
		}
		if !strings.Contains(s, `<div class="sheet__caption">`) {
			t.Errorf("%s sheet lacks the caption block", name)
		}
		if !strings.Contains(s, `data-expired-note`) {
			t.Errorf("%s sheet lacks the expired note above the controls", name)
		}
	}

	// --- Stacked header: chip on its own line after the heading ---
	headStart := strings.Index(approve, `<div class="sheet__head">`)
	if headStart < 0 {
		t.Fatal("approve sheet lacks the header block")
	}
	head := approve[headStart:]
	head = head[:strings.Index(head, "</div>\n      <div class=")+6]
	h1 := strings.Index(head, `id="ask-heading"`)
	chip := strings.Index(head, `class="chip"`)
	if h1 < 0 || chip < 0 || chip < h1 {
		t.Errorf("approve header does not stack the chip below the heading")
	}

	// --- Approve card order: body, where, tag, irreversible note, expired note, options, caption ---
	order := []string{`data-body`, `data-where`, `data-tag`, `data-irreversible-note`, `data-expired-note`, `data-words`, `data-options`, `class="sheet__caption"`, `data-status`, `data-terminal`}
	last := -1
	for _, k := range order {
		i := strings.Index(approve, k)
		if i < 0 {
			t.Errorf("approve sheet lacks %s", k)
			continue
		}
		if i < last {
			t.Errorf("approve sheet has %s out of order", k)
		}
		last = i
	}
	for _, want := range []string{
		`Mr. Code needs your answer`,
		`<pre class="prompt-block" data-body tabindex="0"></pre>`,
		`<p class="where" data-where hidden></p>`,
		`This step cannot be undone.`,
		`You can also answer in your terminal.`,
		`role="status" aria-live="polite"`,
	} {
		if !strings.Contains(approve, want) {
			t.Errorf("approve sheet lacks %q", want)
		}
	}
	// The retired phone-only note and the raw prompt target are gone.
	for _, retired := range []string{`data-more`, `More choices are in your terminal.`, `data-prompt`} {
		if strings.Contains(approve, retired) {
			t.Errorf("approve sheet still carries retired %q", retired)
		}
	}
	// The body block sits above the where line, which sits above the tag.
	bodyAt := strings.Index(approve, `data-body`)
	whereAt := strings.Index(approve, `data-where`)
	tagAt := strings.Index(approve, `data-tag`)
	if bodyAt < 0 || whereAt < 0 || tagAt < 0 || bodyAt > whereAt || whereAt > tagAt {
		t.Errorf("approve sheet does not put the where line under the body block and above the tag")
	}

	// The owner's words go with the choice, on the approval and the plan
	// card; a key card takes the key alone.
	if strings.Contains(secret, "data-words") {
		t.Errorf("the key sheet takes words")
	}
	for _, want := range []string{
		"answerBody(ask, value, wordsEl && wordsEl.value)",
		"answerBody(ask, value, words)",
		"if (words) body.text = words;",
		"ask.kind === 'plan' && field ? field.value : ''",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}

	// --- Question sheet: the "?" glyph before "Mr. Code asks" ---
	for _, want := range []string{
		`<div class="sheet__heading" id="ask-heading-q"><span class="qmark" aria-hidden="true">?</span>Mr. Code asks</div>`,
		`class="sheet sheet--question"`,
		`placeholder="Or type another answer…"`,
		`data-send-answer>Send answer</button>`,
		`You can also answer in your terminal.`,
	} {
		if !strings.Contains(question, want) {
			t.Errorf("question sheet lacks %q", want)
		}
	}
	if strings.Contains(question, `<span class="qmark">?`) {
		t.Errorf("the ? span must be aria-hidden")
	}
	qExp := strings.Index(question, `data-expired-note`)
	qOpts := strings.Index(question, `data-options`)
	if qExp < 0 || qOpts < 0 || qExp > qOpts {
		t.Errorf("question sheet does not show the expired note above the options")
	}

	// --- Secret sheet: the key's name, the why text, a hidden field ---
	for _, want := range []string{
		`<div class="sheet__heading" id="ask-heading-s">A key is needed</div>`,
		`<div class="secret-name" data-secret-name></div>`,
		`<div class="secret-prompt" data-prompt hidden></div>`,
		`type="password" data-answer-input`,
		`data-send-answer>Use this key</button>`,
		`You can also type it in your terminal.`,
	} {
		if !strings.Contains(secret, want) {
			t.Errorf("secret sheet lacks %q", want)
		}
	}
	// Every card folds away to read the chat.
	for name, tplText := range map[string]string{"approve": approve, "question": question, "secret": secret} {
		if !strings.Contains(tplText, `data-toggle aria-expanded="true">Hide</button>`) {
			t.Errorf("%s sheet lacks the Hide button", name)
		}
	}

	// --- Stylesheet ---
	for _, want := range []string{
		"background: #FFFFFF;",
		"border: 1px solid rgba(11, 12, 20, 0.08);",
		"border-radius: 22px 22px 0 0;",
		"box-shadow: 0 24px 60px -32px rgba(65, 97, 251, 0.35);",
		"max-height: 72dvh;",
		".grab {",
		"width: 36px;",
		"height: 4px;",
		"background: #E3E1EC;",
		".sr-summary {",
		"clip-path: inset(50%);",
		"flex-direction: column;",
		"font-size: 1.45rem;",
		"letter-spacing: -0.025em;",
		"font-family: var(--sans);",
		"font-size: 1.125rem;",
		"font-size: 1.6rem;",
		"font-size: 1.55rem;",
		"color: #EDEEF7;",
		"background-color: #0B0C14;",
		"linear-gradient(180deg, #1494FA, #4161FB, #8531FC), linear-gradient(#0B0C14, #0B0C14)",
		".prompt-block--danger",
		"linear-gradient(180deg, #CF222E, #CF222E), linear-gradient(#0B0C14, #0B0C14)",
		".body-line {",
		"white-space: pre;",
		".body-line--command,",
		".body-line--path {",
		"color: #F3F3F6;",
		"font-weight: 700;",
		".body-line--add { color: #3FB950; }",
		".body-line--del { color: #F47067; }",
		".body-line--hunk { color: #9AA3B2; }",
		".body-line--text { color: #EDEEF7; }",
		".where {",
		"overflow-wrap: anywhere;",
		".where[hidden] { display: none; }",
		"color: #1A7F37;",
		"background: rgba(26, 127, 55, 0.08);",
		"background: rgba(207, 34, 46, 0.07);",
		"min-height: 52px;",
		"padding: 0.8rem 1rem 0.8rem 2.8rem;",
		"border-radius: 14px;",
		".opt-btn--ink {",
		"background: #0B0C14;",
		".opt-btn__radio {",
		"width: 18px;",
		"height: 18px;",
		"width: 8px;",
		"height: 8px;",
		".opt-btn__default {",
		"font-size: 0.8125rem;",
		".sheet__caption {",
		".sheet__status--red { color: #CF222E; }",
		".sheet__status--ok { color: #1A7F37; }",
		".sheet__expired {",
		// S4: the "?" glyph and the numbered options.
		".qmark {",
		"color: #4161FB;",
		"margin-right: 0.35rem;",
		".opt-num {",
		"min-width: 1.5em;",
		"display: inline-block;",
		".opt-btn--numbered {",
		// S5: the key name, the terminal's note and the phone line.
		".secret-name {",
		"font-weight: 500;",
		"text-overflow: ellipsis;",
		"max-width: 60%;",
		"vertical-align: bottom;",
		".secret-note {",
		"font-size: 0.875rem;",
		"line-height: 1.5;",
		"font-size: 0.95rem;",
		"font-weight: 600;",
		".sheet--notice {",
		"box-shadow: 0 0 0 2px rgba(65, 97, 251, 0.25)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// The amber glow ring on the marked choice and the red filled danger
	// option are gone.
	if strings.Contains(css, ".opt-btn--danger") {
		t.Errorf("app.css still carries the red filled .opt-btn--danger rule")
	}
	if strings.Contains(css, "box-shadow: 0 0 0 2px var(--amber) inset") || strings.Contains(css, ".opt-btn--marked {\n  box-shadow") {
		t.Errorf("app.css still gives the marked choice an inset glow ring")
	}
	// The sheet's heading and chip are sans, not mono.
	chipRule := css[strings.Index(css, "\n.chip {"):]
	chipRule = chipRule[:strings.Index(chipRule, "}")]
	if !strings.Contains(chipRule, "font-family: var(--sans)") {
		t.Errorf("the project chip is not set in the sans face")
	}

	// --- app.js wiring ---
	for _, want := range []string{
		"opt-btn__radio",
		"opt-btn__default",
		"opt-btn--ink",
		"opt-btn--marked",
		`setAttribute('aria-current', 'true')`,
		"prompt-block--danger",
		"'#sr-approve'",
		"'#sr-question'",
		"'#sr-secret'",
		"Default choice: ",
		"Warning: this step cannot be undone.",
		"This can be undone with /undo.",
		"data-expired-note",
		// S4 renders the terminal's numbered question card: a muted number
		// span beside the label, the radio and default word on the
		// highlighted one.
		"opt-btn--numbered",
		"'opt-num'",
		"(i + 1) + '.'",
		// S5 renders the terminal's own secret card: the key's name beside
		// the heading, the why text, the terminal's note and the phone line.
		"data-secret-name",
		"secretTitlePrefix",
		"Only dots show. It goes straight to Mr. Code on your computer and the commands that run there use it. It is never shown or sent to the model, and is kept only in the project\\'s .env, if the app needs it.",
		"secretNote",
		"You can also type it in your terminal.",
		"secretType",
		"function sendSecret(ask, input)",
		"input.value = '';",
		// S3 renders the terminal's own card: cleaned body lines by kind,
		// the where line, the plain tag words and every option in order.
		"body-line body-line--",
		"renderBody(promptEl, ask)",
		"data-where",
		"whereEl.textContent = where.join(' · ')",
		"'can be undone'",
		"'only reads'",
		"'⚠ cannot be undone'",
		"ask.options.slice()",
		"options.forEach(function (opt) {",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// The retired phone-only code is gone (S3 notes, S5 header and lines).
	for _, retired := range []string{
		"moreChoices", "More choices are in your terminal.", "canUndoTag", "cannotUndoTag", "[data-more]", "data-more",
		"secretHeader", "secretText", "nothingToType", ".secret-text", ".sheet__quiet",
	} {
		if strings.Contains(js, retired) {
			t.Errorf("app.js still carries retired code %q", retired)
		}
	}
	// S4 numbers every option, in order, with the number outside the label
	// span; buildQuestionSheet never slices or filters the option list.
	if !strings.Contains(js, "optionButton(opt, highlighted, '', function (v) {") ||
		!strings.Contains(js, "}, (i + 1) + '.'));") {
		t.Errorf("buildQuestionSheet does not pass the option number to optionButton")
	}
	// S5 reads the key name from ask.secret and never builds an input.
	if !strings.Contains(js, "node.querySelector('[data-secret-name]').textContent = keyName;") {
		t.Errorf("buildSecretSheet does not fill the key name from ask.secret")
	}
	if strings.Contains(js, "opt-btn--danger") {
		t.Errorf("app.js still applies opt-btn--danger")
	}
	if strings.Contains(js, "'opt-btn__mark'") {
		t.Errorf("app.js still builds the old bullet mark")
	}
}

func TestAppScriptAPIUsage(t *testing.T) {
	js := readFS(t, "app.js")
	for _, want := range []string{
		"'/api/pair'", "'/api/session'", "'/api/message'", "'/api/answer'",
		"'/ws'", "credentials: 'same-origin'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// The reconnect backoff and the 30 s silence rule are in the script.
	for _, want := range []string{"1000, 2000, 4000, 8000, 10000", "30000"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}

// freePort reserves a loopback port and releases it for the test daemon.
// (Port 0 in daemon.Options means "the configured port, 8790", so a real
// free port number is passed instead.)
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// startDaemon starts a real daemon on a free loopback port with a temp
// state folder short enough for a unix socket on macOS.
func startDaemon(t *testing.T) *daemon.Daemon {
	t.Helper()
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "nodweb-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	d, err := daemon.Start(daemon.Options{Dir: dir, Port: freePort(t)})
	if err != nil {
		t.Fatalf("daemon.Start: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("daemon.Close: %v", err)
		}
	})
	return d
}

func TestServerServesShellWithoutCookieAndProtectsSession(t *testing.T) {
	d := startDaemon(t)
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Public app files: 200 with no cookie, with the right content type.
	public := []struct {
		path string
		ct   string
		sig  []byte
	}{
		{"/", "text/html", nil},
		{"/index.html", "text/html", nil},
		{"/app.js", "text/javascript", nil},
		{"/app.css", "text/css", nil},
		{"/manifest.webmanifest", "application/manifest+json", nil},
		{"/icons/icon-192.png", "image/png", []byte{0x89, 'P', 'N', 'G'}},
		{"/icons/icon-512.png", "image/png", []byte{0x89, 'P', 'N', 'G'}},
		{"/icons/icon-maskable-512.png", "image/png", []byte{0x89, 'P', 'N', 'G'}},
		{"/icons/apple-touch-icon.png", "image/png", []byte{0x89, 'P', 'N', 'G'}},
		{"/fonts/instrument-sans.woff2", "font/woff2", []byte("wOF2")},
		{"/fonts/geist-mono.woff2", "font/woff2", []byte("wOF2")},
	}
	for _, p := range public {
		resp, err := client.Get(srv.URL + p.path)
		if err != nil {
			t.Fatalf("GET %s: %v", p.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s without cookie = %d, want 200", p.path, resp.StatusCode)
		}
		if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, p.ct) {
			t.Errorf("GET %s content-type = %q, want prefix %q", p.path, got, p.ct)
		}
		if p.sig != nil && !bytes.HasPrefix(body, p.sig) {
			t.Errorf("GET %s body does not start with the expected signature", p.path)
		}
		cache := resp.Header.Get("Cache-Control")
		if strings.HasPrefix(p.path, "/fonts/") {
			if !strings.Contains(cache, "immutable") || !strings.Contains(cache, "max-age=31536000") {
				t.Errorf("GET %s cache-control = %q, want long immutable cache", p.path, cache)
			}
		} else if cache != "no-cache" {
			t.Errorf("GET %s cache-control = %q, want no-cache", p.path, cache)
		}
		if p.path == "/" {
			for _, want := range []string{"Pair this phone with Mr. Code", "/app.js", "/app.css", "/manifest.webmanifest"} {
				if !strings.Contains(string(body), want) {
					t.Errorf("GET / body lacks %q", want)
				}
			}
		}
	}

	// Protected: 401 without a cookie.
	for _, path := range []string{"/api/session", "/ws"} {
		resp, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without cookie = %d, want 401", path, resp.StatusCode)
		}
		if !strings.Contains(string(body), `"unauthorized"`) {
			t.Errorf("GET %s 401 body = %q, want error unauthorized", path, body)
		}
	}

	// Pair with a real single-use code from the daemon's own pairing manager.
	code, err := d.PairManager().Issue()
	if err != nil {
		t.Fatalf("Issue code: %v", err)
	}
	pairBody, _ := json.Marshal(map[string]string{"code": code})
	resp, err := client.Post(srv.URL+"/api/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/pair = %d, want 200", resp.StatusCode)
	}
	var token *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "nod_token" {
			token = c
		}
	}
	if token == nil {
		t.Fatalf("pairing set no nod_token cookie")
	}

	// With the cookie the session snapshot answers 200 and names the fields
	// the app reads.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/session", nil)
	req.AddCookie(token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET /api/session with cookie: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/session with cookie = %d, want 200", resp.StatusCode)
	}
	var snap map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("session snapshot is not JSON: %v", err)
	}
	for _, field := range []string{"paired", "project", "status", "pill", "busy", "task", "blocks", "ask", "linkAlive"} {
		if _, ok := snap[field]; !ok {
			t.Errorf("snapshot lacks %q", field)
		}
	}
	if snap["paired"] != true {
		t.Errorf("snapshot paired = %v, want true after pairing", snap["paired"])
	}
	task, ok := snap["task"].(map[string]any)
	if !ok {
		t.Fatalf("snapshot task is not an object: %v", snap["task"])
	}
	for _, field := range []string{"n", "title", "total"} {
		if _, ok := task[field]; !ok {
			t.Errorf("snapshot task lacks %q", field)
		}
	}
}

func TestServerServesFromCustomFS(t *testing.T) {
	// The daemon's Handler takes a file system; the embedded one is the
	// default, and a test FS can stand in (the daemon tests use this).
	d := startDaemon(t)
	srv := httptest.NewServer(d.Handler(os.DirFS(t.TempDir())))
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET / from an empty FS = %d, want 404", resp.StatusCode)
	}
	// /api/session without a cookie is still 401 whatever the FS.
	resp, err = http.Get(srv.URL + "/api/session")
	if err != nil {
		t.Fatalf("GET /api/session: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/session = %d, want 401", resp.StatusCode)
	}
}

func TestEmbeddedIndexAndFSIndexAgree(t *testing.T) {
	// The store's "/" is index.html.
	data, err := fs.ReadFile(web.FS(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<!doctype html>") {
		t.Fatalf("index.html is not an HTML document")
	}
	// No placeholder text remains.
	if strings.Contains(string(data), "Phone remote for Mr. Code.</p>") && !strings.Contains(string(data), "Pair this phone") {
		t.Fatalf("the placeholder shell is still being served")
	}
	// The web files live beside embed.go (the package embeds its own dir).
	if _, err := os.Stat("app.js"); err != nil {
		t.Fatalf("web/app.js missing: %v", err)
	}
}
