package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// remoteSeg is a piece of a line as the terminal colours it: its words, the
// meaning of its colour (ok, warn, bad, accent, dim, tool, blue, violet,
// line) and whether it is bold. The phone shows each meaning in its own
// colours, so a colour made for a dark terminal still reads on a light page.
type remoteSeg struct {
	T string `json:"t"`
	R string `json:"r,omitempty"`
	B bool   `json:"b,omitempty"`
}

// remoteFacts is what Mr. Code's header and footer say, as facts for the
// phone to draw its own way: the same values and the same rules as the
// terminal's (View), without the terminal's look. A tone is the meaning of a
// colour: ok, warn, bad, accent or "" for plain.
type remoteFacts struct {
	Type        string             `json:"type"`
	Connection  remoteFact         `json:"connection"`
	Activity    *remoteFact        `json:"activity,omitempty"`
	PlanLocked  bool               `json:"planLocked,omitempty"`
	Permission  string             `json:"permission,omitempty"`
	Model       string             `json:"model,omitempty"`
	Backup      bool               `json:"backup,omitempty"`
	Context     *remoteFact        `json:"context,omitempty"`
	Cost        *remoteFact        `json:"cost,omitempty"`
	Branch      string             `json:"branch,omitempty"`
	Links       []remoteFooterLink `json:"links,omitempty"`
	Notice      *remoteFact        `json:"notice,omitempty"`
	PlanWaiting bool               `json:"planWaiting,omitempty"`
}

// remoteFact is one fact: its words, its tone, and for a clock the time it
// started (Unix milliseconds), so the phone counts it without new messages.
type remoteFact struct {
	Text  string `json:"text"`
	Tone  string `json:"tone,omitempty"`
	Since int64  `json:"since,omitempty"`
	Est   bool   `json:"est,omitempty"`
}

// remoteFooterLink is a footer link: its words and the command a tap on the
// phone sends, as the terminal's click opens the same thing.
type remoteFooterLink struct {
	Text    string `json:"text"`
	Command string `json:"command"`
}

// keyHint is a piece of a status line that names a terminal key.
var keyHint = regexp.MustCompile(`\b(Esc|Enter|Tab|Ctrl\+|Shift\+|PgUp|PgDn|F\d+\b)`)

// phoneWords leaves out the pieces of a status line that name terminal keys
// ("Waiting for model · Esc cancels" is "Waiting for model"): a phone has
// none of them. "" when every piece names a key.
func phoneWords(s string) string {
	var kept []string
	for _, part := range strings.Split(s, " · ") {
		if !keyHint.MatchString(part) {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " · ")
}

// toneOf is level's meaning: green with room, amber past 70%, red past 90%.
func toneOf(share float64) string {
	switch {
	case share >= 0.9:
		return "bad"
	case share >= 0.7:
		return "warn"
	}
	return "ok"
}

// remoteFacts follows View's header and footer rule for rule.
func (m *model) remoteFacts() remoteFacts {
	f := remoteFacts{Type: "facts"}
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking"
	}
	lowerAPI := strings.ToLower(apiStatus)
	switch {
	case strings.Contains(lowerAPI, "fail") || strings.Contains(lowerAPI, "setup") || strings.Contains(lowerAPI, "error"):
		f.Connection = remoteFact{Text: apiStatus, Tone: "bad"}
	case strings.Contains(lowerAPI, "connected") && m.modelName == "":
		f.Connection = remoteFact{Text: "No model · /model", Tone: "warn"}
	case strings.Contains(lowerAPI, "connected"):
		f.Connection = remoteFact{Text: apiStatus, Tone: "ok"}
	default:
		f.Connection = remoteFact{Text: apiStatus}
	}
	switch {
	case m.busy:
		label := m.turnPhase()
		tone := "accent"
		if m.pending != nil || label == "Running tool" || label == "Reconnecting" || label == "Retrying" {
			tone = "warn"
		}
		started := m.phaseStarted
		if started.IsZero() {
			started = m.turnStarted
		}
		if label == "Verifying" && !m.checkStarted.IsZero() {
			started = m.checkStarted
		}
		if label == "Running tool" {
			for i := len(m.blocks) - 1; i >= 0; i-- {
				if b := m.blocks[i]; b.toolState == "Running" && !b.started.IsZero() {
					started = b.started
					break
				}
			}
		}
		heard := started
		if at := time.Unix(0, atomic.LoadInt64(&m.heardAt)); at.After(heard) {
			heard = at
		}
		if silent := time.Since(heard); label == "Thinking" && !started.IsZero() && silent >= time.Minute {
			model := m.modelName
			if _, active := m.activeOrchestraRole(); active != "" {
				model = active
			}
			label, tone, started = "No response from "+model, "warn", heard
		}
		if (m.coderModel != "" || m.orchestraRole != "") && m.pending == nil {
			role, _ := m.activeOrchestraRole()
			if label == "Verifying" {
				role = "Mr. Code"
			}
			label = role + " · " + label
		}
		f.Activity = &remoteFact{Text: label, Tone: tone}
		if !started.IsZero() {
			f.Activity.Since = started.UnixMilli()
		}
	case m.planReviewOpen():
		f.Activity = &remoteFact{Text: "Waiting for you", Tone: "warn"}
	case m.turnStopped:
		f.Activity = &remoteFact{Text: "Stopped · see chat", Tone: "warn"}
	}
	f.PlanLocked = m.sessionPlan != "" && !m.working && m.board.Total == 0
	f.Permission = map[string]string{"auto": "Auto", "edits": "Edits", "trusted": "Trusted"}[m.permissionMode]

	activeModel := m.modelName
	if m.coderModel != "" || m.orchestraRole != "" {
		_, activeModel = m.activeOrchestraRole()
	}
	if activeModel != "" {
		shown := m.servingModel(activeModel)
		_, name, namespaced := strings.Cut(shown, "/")
		if !namespaced {
			name = shown
		}
		f.Model, f.Backup = name, shown != activeModel
	}
	if limit := m.contextLimits[activeModel]; limit > 0 && m.lastPromptTokens > 0 && footerShows("context") {
		pct := int(float64(m.lastPromptTokens) / float64(limit) * 100)
		text := fmt.Sprintf("%d%%", pct)
		if pct == 0 {
			text = "<1%"
		}
		f.Context = &remoteFact{Text: text, Tone: toneOf(float64(pct) / 100)}
	}
	if m.footerBranch != "" && footerShows("branch") {
		f.Branch = m.footerBranch
	}
	if cost, est := m.spendLine(); cost != "" && footerShows("cost") {
		f.Cost = &remoteFact{Text: cost, Tone: toneOf(m.spendShare()), Est: est}
	}
	for _, link := range m.footerLinks() {
		// The phone has its own Review button and scrolls by itself; the
		// shells link opens what the terminal's click opens.
		if strings.HasSuffix(link.label, "running") {
			f.Links = append(f.Links, remoteFooterLink{Text: link.label, Command: "/shells"})
		}
	}
	notice := m.status != "" && m.status != "Ready" && !strings.HasPrefix(m.status, "Waiting for your") && (!m.busy || m.turnPhase() == "Working")
	switch {
	case notice && phoneWords(ansi.Strip(m.status)) != "":
		f.Notice = &remoteFact{Text: phoneWords(ansi.Strip(m.status)), Tone: "warn"}
	case m.updateInstalled:
		ready := "Update ready · /restart"
		if m.updateReady != "" {
			ready = m.updateReady + " ready · /restart"
		}
		f.Notice = &remoteFact{Text: ready, Tone: "ok"}
	case m.updateInstalling:
		f.Notice = &remoteFact{Text: "Installing update…"}
	case m.updateVersion != "":
		f.Notice = &remoteFact{Text: "Update " + m.updateVersion + " · /update", Tone: "warn"}
	}
	// Waiting: ready, and not the card the phone shows now.
	f.PlanWaiting = m.planReviewReady() && m.pending == nil && !m.busy && m.screenKind() != "plan"
	return f
}

// remoteInfoRow is one row of the Status, Usage or State card: its label and
// its value's lines, each piece with the meaning of its colour.
type remoteInfoRow struct {
	Label string        `json:"label"`
	Value [][]remoteSeg `json:"value"`
}

// remoteInfoRows are a card's rows as the phone draws them.
func (m *model) remoteInfoRows(rows [][2]string) []remoteInfoRow {
	var out []remoteInfoRow
	for _, row := range rows {
		if strings.TrimSpace(row[1]) == "" {
			continue
		}
		out = append(out, remoteInfoRow{Label: ansi.Strip(row[0]), Value: m.remoteStyled(row[1])})
	}
	return out
}

// remoteStyled turns text the terminal draws into lines of pieces.
func (m *model) remoteStyled(s string) [][]remoteSeg {
	roles := m.colourRoles()
	var out [][]remoteSeg
	for _, line := range strings.Split(s, "\n") {
		out = append(out, styledLine(line, roles))
	}
	return out
}

type colourRole struct {
	role    string
	r, g, b int
}

// colourRoles names the colours of the theme in use by what they mean.
func (m *model) colourRoles() []colourRole {
	var roles []colourRole
	add := func(role, hex string) {
		if r, g, b, ok := hexRGB(hex); ok {
			roles = append(roles, colourRole{role, r, g, b})
		}
	}
	for _, t := range themes {
		if t.name != m.themeName && !(m.themeName == "" && t.name == "dark") {
			continue
		}
		add("accent", string(t.accent))
		add("dim", string(t.muted))
		add("line", string(t.border))
		add("ok", string(t.add))
		add("bad", string(t.del))
		add("warn", string(t.warning))
		add("tool", string(t.tool))
		add("", string(t.text))
	}
	add("blue", "#1494FA")
	add("violet", "#8531FC")
	return roles
}

func hexRGB(hex string) (int, int, int, bool) {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff), true
}

// styledLine reads the colour codes of one line (true colour, 256 colours
// or the 16 basic ones) and gives each piece the nearest meaning.
func styledLine(line string, roles []colourRole) []remoteSeg {
	var segs []remoteSeg
	role, bold := "", false
	var text strings.Builder
	flush := func() {
		if text.Len() == 0 {
			return
		}
		if n := len(segs); n > 0 && segs[n-1].R == role && segs[n-1].B == bold {
			segs[n-1].T += text.String()
		} else {
			segs = append(segs, remoteSeg{T: text.String(), R: role, B: bold})
		}
		text.Reset()
	}
	for i := 0; i < len(line); {
		if line[i] != 0x1b || i+1 >= len(line) || line[i+1] != '[' {
			text.WriteByte(line[i])
			i++
			continue
		}
		end := i + 2
		for end < len(line) && (line[end] < 0x40 || line[end] > 0x7e) {
			end++
		}
		if end >= len(line) {
			break
		}
		if line[end] == 'm' {
			flush()
			role, bold = sgrRole(line[i+2:end], roles, role, bold)
		}
		i = end + 1
	}
	flush()
	return segs
}

func sgrRole(params string, roles []colourRole, role string, bold bool) (string, bool) {
	if params == "" {
		return "", false
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		n, _ := strconv.Atoi(parts[i])
		switch {
		case n == 0:
			role, bold = "", false
		case n == 1:
			bold = true
		case n == 22:
			bold = false
		case n == 39:
			role = ""
		case n >= 30 && n <= 37, n >= 90 && n <= 97:
			r, g, b := basicRGB(n)
			role = nearestRole(r, g, b, roles)
		case n == 38 && i+1 < len(parts):
			if parts[i+1] == "2" && i+4 < len(parts) {
				r, _ := strconv.Atoi(parts[i+2])
				g, _ := strconv.Atoi(parts[i+3])
				b, _ := strconv.Atoi(parts[i+4])
				role = nearestRole(r, g, b, roles)
				i += 4
			} else if parts[i+1] == "5" && i+2 < len(parts) {
				c, _ := strconv.Atoi(parts[i+2])
				r, g, b := xtermRGB(c)
				role = nearestRole(r, g, b, roles)
				i += 2
			}
		case n == 48 && i+1 < len(parts):
			// A background colour is not carried; skip its numbers.
			if parts[i+1] == "2" {
				i += 4
			} else {
				i += 2
			}
		}
	}
	return role, bold
}

// nearestRole gives a colour the meaning of the closest theme colour, or
// none when no theme colour is near.
func nearestRole(r, g, b int, roles []colourRole) string {
	best, bestD := "", 1<<30
	for _, c := range roles {
		d := (r-c.r)*(r-c.r) + (g-c.g)*(g-c.g) + (b-c.b)*(b-c.b)
		if d < bestD {
			best, bestD = c.role, d
		}
	}
	if bestD > 3*70*70 {
		return ""
	}
	return best
}

func basicRGB(n int) (int, int, int) {
	table := [8][3]int{{0, 0, 0}, {205, 49, 49}, {13, 188, 121}, {229, 229, 16}, {36, 114, 200}, {188, 63, 188}, {17, 168, 205}, {229, 229, 229}}
	if n >= 90 {
		c := table[n-90]
		return min(255, c[0]+40), min(255, c[1]+40), min(255, c[2]+40)
	}
	c := table[n-30]
	return c[0], c[1], c[2]
}

func xtermRGB(c int) (int, int, int) {
	switch {
	case c < 8:
		return basicRGB(30 + c)
	case c < 16:
		return basicRGB(90 + c - 8)
	case c < 232:
		c -= 16
		step := func(v int) int {
			if v == 0 {
				return 0
			}
			return 55 + v*40
		}
		return step(c / 36), step(c / 6 % 6), step(c % 6)
	}
	v := 8 + (c-232)*10
	return v, v, v
}
