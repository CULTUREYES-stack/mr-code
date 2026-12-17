package main

import (
	"bytes"
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// smallTerminal is enough of a terminal to see what the owner would see: it
// wraps late, as xterm and Terminal.app do, and scrolls at the last row.
type smallTerminal struct {
	sync.Mutex
	w, h, x, y int
	wrap       bool
	rows       [][]string
}

func newSmallTerminal(w, h int) *smallTerminal {
	t := &smallTerminal{w: w, h: h}
	for range h {
		t.rows = append(t.rows, t.blank())
	}
	return t
}

func (t *smallTerminal) blank() []string { return strings.Split(strings.Repeat(" ", t.w), "") }

func (t *smallTerminal) down() {
	if t.y == t.h-1 {
		t.rows = append(t.rows[1:], t.blank())
	} else {
		t.y++
	}
	t.wrap = false
}

func (t *smallTerminal) Write(b []byte) (int, error) {
	t.Lock()
	defer t.Unlock()
	for s := string(b); len(s) > 0; {
		seq, width, n, _ := ansi.DecodeSequence(s, 0, nil)
		if n == 0 {
			break
		}
		s = s[n:]
		switch {
		case width > 0:
			if t.wrap || t.x+width > t.w {
				t.x = 0
				t.down()
			}
			t.rows[t.y][t.x] = seq
			for k := 1; k < width; k++ {
				t.rows[t.y][t.x+k] = ""
			}
			if t.x += width; t.x >= t.w {
				t.x, t.wrap = t.w-1, true
			}
		case seq[0] >= 0x80:
			// A mark that joins the character before it.
			at := t.x - 1
			if t.wrap {
				at = t.x
			}
			for at > 0 && t.rows[t.y][at] == "" {
				at--
			}
			t.rows[t.y][max(0, at)] += seq
		case seq == "\r":
			t.x, t.wrap = 0, false
		case seq == "\n", seq == "\v", seq == "\f":
			t.down()
		case seq == "\b":
			t.x, t.wrap = max(0, t.x-1), false
		case strings.HasPrefix(seq, "\x1b["):
			parts := strings.Split(strings.Trim(seq[2:len(seq)-1], "?"), ";")
			arg := func(i int) int {
				if i < len(parts) {
					v, _ := strconv.Atoi(parts[i])
					return v
				}
				return 0
			}
			switch seq[len(seq)-1] {
			case 'H':
				t.y, t.x, t.wrap = min(t.h-1, max(1, arg(0))-1), max(1, arg(1))-1, false
			case 'K':
				copy(t.rows[t.y][t.x:], t.blank())
			case 'J':
				from := t.y + 1
				if arg(0) == 2 {
					from = 0
				} else {
					copy(t.rows[t.y][t.x:], t.blank())
				}
				for i := from; i < t.h; i++ {
					t.rows[i] = t.blank()
				}
			}
		}
	}
	return len(b), nil
}

func (t *smallTerminal) text() string {
	t.Lock()
	defer t.Unlock()
	var out []string
	for _, row := range t.rows {
		out = append(out, strings.TrimRight(strings.Join(row, ""), " "))
	}
	return strings.Join(out, "\n")
}

type onScreen struct {
	m    *model
	last *string
	mu   *sync.Mutex
}

func (s onScreen) Init() tea.Cmd { return nil }
func (s onScreen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if act, ok := msg.(func(*model)); ok {
		act(s.m)
		return s, nil
	}
	_, cmd := s.m.Update(msg)
	return s, cmd
}
func (s onScreen) View() string {
	frame := s.m.View()
	s.mu.Lock()
	*s.last = frame
	s.mu.Unlock()
	return frame
}

// What the owner sees is exactly what Mr. Code drew, whatever characters a
// model or a program sends, and a screen that was moved from outside repairs
// itself while work runs.
func TestTheScreenStaysTrueWhileTextArrives(t *testing.T) {
	for name, c := range map[string]struct{ kind, text string }{
		"thinking":        {"thinking", "look at this line of reasoning, it goes on until the very end of the row and then some more\n"},
		"vertical tab":    {"thinking", "a\vb\fc\n"},
		"arabic":          {"thinking", "اسمح لهولا سينيور باستخدام الميكروفون عند الضغط المطوّل للتحدث\n"},
		"progress":        {"output", "10%\r20%\r\nnext\b\b line\n"},
		"cursor moves":    {"output", "a\x1b[1A\x1b[2Kb\n"},
		"reply":           {"text", "one\vtwo\x1b[2J\r\n"},
		"moved by itself": {"moved", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := demoModel()
			m.streamQueue = make(chan tea.Msg)
			m.busy, m.status = true, "Waiting for model"
			m.turnStarted, m.phaseStarted = time.Now(), time.Now()
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: "run", toolName: "run_command", toolState: "Running", started: time.Now()})
			screen, last, mu := newSmallTerminal(92, 45), "", sync.Mutex{}
			p := tea.NewProgram(onScreen{&m, &last, &mu}, tea.WithInput(&bytes.Buffer{}), tea.WithOutput(&steadyScreen{smallTerminal: screen}), tea.WithAltScreen(), tea.WithoutSignalHandler(), tea.WithFPS(120))
			same := func() bool {
				mu.Lock()
				want := last
				mu.Unlock()
				var rows []string
				for _, row := range strings.Split(want, "\n") {
					rows = append(rows, strings.TrimRight(ansi.Strip(row), " "))
				}
				return strings.TrimRight(screen.text(), "\n") == strings.TrimRight(strings.Join(rows, "\n"), "\n")
			}
			ok := false
			go func() {
				defer p.Quit()
				p.Send(tea.WindowSizeMsg{Width: 92, Height: 45})
				time.Sleep(50 * time.Millisecond)
				if c.kind == "moved" {
					for range 4 {
						screen.Lock()
						screen.y = screen.h - 1
						screen.down()
						screen.Unlock()
					}
					if same() {
						return
					}
					for range repaintEvery {
						p.Send(func(m *model) { m.frame++ })
					}
					p.Send(func(m *model) { m.frame = repaintEvery - 1 })
					p.Send(tickMsg{})
				} else {
					for range 14 {
						p.Send(func(m *model) {
							m.handleEvent(uiEvent{kind: c.kind, text: c.text})
							m.blocks[len(m.blocks)-1].open = true
							m.refreshTranscript()
						})
						time.Sleep(10 * time.Millisecond)
					}
				}
				for range 40 {
					time.Sleep(50 * time.Millisecond)
					if ok = same(); ok {
						return
					}
				}
			}()
			if _, err := p.Run(); err != nil {
				t.Fatal(err)
			}
			if !ok {
				want, got := strings.Split(ansi.Strip(last), "\n"), strings.Split(screen.text(), "\n")
				for i := range max(len(want), len(got)) {
					if i >= len(want) || i >= len(got) || strings.TrimRight(want[i], " ") != got[i] {
						t.Fatalf("row %d of %d is not what was drawn\n drawn: %q\n shown: %q", i, len(want), want[min(i, len(want)-1)], got[min(i, len(got)-1)])
					}
				}
			}
		})
	}
}

// Every theme has its own background, and its words can be read on it.
func TestThemesChangeTheBackgroundAndStayReadable(t *testing.T) {
	light := func(c lipgloss.Color) float64 {
		n, err := strconv.ParseUint(strings.TrimPrefix(string(c), "#"), 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for i, weight := range []float64{0.0722, 0.7152, 0.2126} {
			v := float64(n>>(8*i)&255) / 255
			if v <= 0.04045 {
				v /= 12.92
			} else {
				v = math.Pow((v+0.055)/1.055, 2.4)
			}
			sum += weight * v
		}
		return sum
	}
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	m := demoModel()
	defer func() { lipgloss.SetColorProfile(before); m.applyTheme("dark") }()
	m.width, m.height = 80, 30
	seen := map[string]bool{}
	for _, theme := range themes {
		m.applyTheme(theme.name)
		frame := m.View()
		if theme.back == "" {
			if strings.Contains(frame, "\x1b[48;") {
				t.Errorf("%s paints a background", theme.name)
			}
			continue
		}
		for name, c := range map[string]lipgloss.Color{"text": theme.text, "accent": theme.accent, "muted": theme.muted, "add": theme.add, "del": theme.del, "warning": theme.warning, "tool": theme.tool} {
			a, b := light(c), light(theme.back)
			if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 4.5 && !(theme.name == "nord" && ratio >= 3) {
				t.Errorf("%s %s is hard to read: %.1f", theme.name, name, ratio)
			}
		}
		row, _, _ := strings.Cut(frame, "\n")
		if seen[string(theme.back)] || !strings.HasPrefix(row, "\x1b[48;2;") || ansi.StringWidth(row) != 80 {
			t.Errorf("%s has no background of its own: %q", theme.name, row)
		}
		seen[string(theme.back)] = true
		// After any style ends, the background comes back.
		if rest := strings.ReplaceAll(strings.ReplaceAll(frame, "\x1b[0m\x1b[48;", ""), "\x1b[0m\n", ""); strings.Count(rest, "\x1b[0m") > 1 {
			t.Errorf("%s: the terminal's own background shows through", theme.name)
		}
	}
}

// A model that is thinking or writing a step is not silent.
func TestSilenceCountsFromTheLastThingReceived(t *testing.T) {
	m := demoModel()
	m.width, m.height = 110, 30
	m.busy, m.status = true, "Waiting for model"
	m.turnStarted = time.Now().Add(-5 * time.Minute)
	m.phaseStarted = m.turnStarted
	if view := ansi.Strip(m.View()); !strings.Contains(view, "No response from") {
		t.Fatal(view)
	}
	m.heardAt = time.Now().Add(-2 * time.Second).UnixNano()
	if view := ansi.Strip(m.View()); strings.Contains(view, "No response from") || !strings.Contains(view, "Thinking 5m") {
		t.Fatal(view)
	}
}

// While Mr. Code runs a check itself no model owes an answer: the screen says
// it verifies, and the clock starts again when the model is asked.
func TestMrCodesOwnCheckIsNotTheModelsSilence(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	m.width, m.height, m.modelName = 110, 30, "main"
	m.busy, m.status = true, "Waiting for model · Esc cancels"
	m.turnStarted = time.Now().Add(-5 * time.Minute)
	m.Update(nil)
	m.phaseStarted = m.turnStarted
	during := ""
	m.notify = func(string) {
		m.Update(nil)
		during = ansi.Strip(m.View())
	}
	plan := m.readSpec()
	if _, _, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "final"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(during, "No response from") || !regexp.MustCompile(`Verifying \d+s`).MatchString(during) {
		t.Fatalf("while the check ran: %s", during)
	}
	m.Update(nil)
	if view := ansi.Strip(m.View()); strings.Contains(view, "No response from") || !regexp.MustCompile(`Thinking \d+s`).MatchString(view) {
		t.Fatalf("after the check: %s", view)
	}
}

// steadyScreen is the small terminal behind the same output Mr. Code uses.
type steadyScreen struct {
	*smallTerminal
	header string
	sent   []string
}

func (s *steadyScreen) Write(b []byte) (int, error) {
	out := steady(&s.header, b)
	s.sent = append(s.sent, string(out))
	_, err := s.smallTerminal.Write(out)
	return len(b), err
}

// A new state or a ticking clock changes its own part of the header. The name
// and the folder are not drawn again, and the row is still right.
func TestOnlyTheChangedPartOfTheHeaderIsDrawn(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer func() { lipgloss.SetColorProfile(before) }()
	for _, folder := range []string{"/work/checkout", "/work/مشروع جديد"} {
		m := demoModel()
		m.root, m.width, m.height = folder, 100, 30
		m.busy, m.turnStarted, m.phaseStarted = true, time.Now(), time.Now()
		screen := &steadyScreen{smallTerminal: newSmallTerminal(100, 30)}
		var last []string
		// What the renderer sends: a changed row whole, the others skipped.
		draw := func(whole bool) string {
			rows := strings.Split(m.View(), "\n")
			var out strings.Builder
			out.WriteString(ansi.CursorHomePosition)
			for i, row := range rows {
				if whole || last == nil || last[i] != row {
					out.WriteString(row)
					if i < len(rows)-1 {
						out.WriteString("\r")
					}
				}
				if i < len(rows)-1 {
					out.WriteString("\n")
				}
			}
			last = rows
			_, _ = screen.Write([]byte(out.String()))
			if want, got := strings.TrimRight(ansi.Strip(rows[0]), " "), strings.Split(screen.text(), "\n")[0]; want != got {
				t.Fatalf("the header is wrong\n drawn: %q\n shown: %q", want, got)
			}
			return ansi.Strip(screen.sent[len(screen.sent)-1])
		}
		m.status = "Waiting for model"
		if first := draw(true); !strings.Contains(first, "Mr. Code  ") {
			t.Fatal("the first drawing has no header")
		}
		for _, step := range []func(){
			func() { m.status = "Running tool" },
			func() { m.status = "Writing" },
			func() { m.frame++ },
			func() { m.turnStarted = m.turnStarted.Add(-70 * time.Second) },
			func() { m.orchestraRole, m.orchestraModel = "Advisor", "provider/advisor" },
			func() { m.status = "Waiting for model" },
		} {
			step()
			if sent := strings.SplitN(draw(false), "\r\n", 2)[0]; strings.Contains(sent, "Mr. Code") {
				t.Fatalf("a change of state drew the whole header again: %q", sent)
			}
		}
		m.status = "Running tool"
		if whole := draw(true); !strings.Contains(whole, "Mr. Code  ") {
			t.Fatal("a whole drawing must repair the whole header")
		}
	}
}
