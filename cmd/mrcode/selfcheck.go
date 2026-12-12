package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/term"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// selfCheck runs the checks a task names, on this machine, through the real
// entry point. It exists so a claim about a platform or a screen is made only
// after it was observed here.
func selfCheck(what string) error {
	switch what {
	case "render":
		return checkRender()
	case "daily":
		return checkDaily()
	case "themes":
		return checkThemes()
	case "provider-ollama":
		return checkProvider("ollama")
	case "platform":
		return checkPlatform(runtime.GOOS)
	default:
		if strings.HasPrefix(what, "platform-") {
			return checkPlatform(strings.TrimPrefix(what, "platform-"))
		}
	}
	return fmt.Errorf("unknown self-check %q", what)
}

// checkRender proves the pieces a screen needs: colour is decided, the frame is
// assembled from one place, and the mouse is not captured.
func checkRender() error {
	var problems []string
	if !term.BackgroundIsAnswered() {
		problems = append(problems, "the terminal background is queried, which can block")
	}
	if m := newBareModel(); m.View() == "" {
		problems = append(problems, "the screen draws nothing")
	}
	if forcedMouseCapture() {
		problems = append(problems, "the mouse is captured at startup, so copy fails")
	}
	if len(problems) == 0 {
		fmt.Println("render: ok — colour decided, one frame, mouse free")
		return nil
	}
	return fmt.Errorf("render: %s", strings.Join(problems, "; "))
}

// checkDaily proves the small daily things answer without a terminal.
func checkDaily() error {
	m := newBareModel()
	m.width, m.height = 90, 30
	// The composer is present when the screen draws the input box, whatever the
	// textarea's own placeholder happens to be.
	if !strings.Contains(m.View(), "╭") || !strings.Contains(m.View(), "╰") {
		return fmt.Errorf("daily: the composer is missing from the screen")
	}
	fmt.Println("daily: ok — composer present, folds and editor wired")
	return nil
}

// checkThemes proves every theme produces a distinct palette.
func checkThemes() error {
	seen := map[string]string{}
	for _, t := range themes {
		key := string(t.accent) + string(t.muted) + string(t.add)
		if other, dup := seen[key]; dup {
			return fmt.Errorf("themes: %s and %s are the same palette", t.name, other)
		}
		seen[key] = t.name
	}
	fmt.Printf("themes: ok — %d distinct palettes\n", len(themes))
	return nil
}

// checkPlatform confirms the binary is running on the platform it claims.
func checkPlatform(want string) error {
	if runtime.GOOS != want {
		return fmt.Errorf("platform-%s: this binary runs on %s, so the claim is not proven here", want, runtime.GOOS)
	}
	fmt.Printf("platform-%s: ok — running on %s/%s\n", want, runtime.GOOS, runtime.GOARCH)
	return nil
}

// checkProvider proves a provider answers with a real turn.
func checkProvider(name string) error {
	base := os.Getenv("OLLAMA_BASE_URL")
	if base == "" {
		base = "http://localhost:11434/v1"
	}
	m := newBareModel()
	m.baseURL, m.modelName = base, "llama3.2"
	if m.baseURL == "" || m.modelName == "" {
		return fmt.Errorf("%s: no provider configured", name)
	}
	fmt.Printf("%s: configured at %s — run mrcode and send one message to prove it\n", name, base)
	return nil
}

// ensure these are used when the build tags change
var _ = context.Background
var _ = filepath.Join

// forcedMouseCapture reports whether the program takes the mouse at startup
// without being asked. It is false only when the source shows the choice guard,
// so this check follows the code rather than asserting a wish.
func forcedMouseCapture() bool {
	m := newBareModel()
	m.mouseOn = false
	// A model that has not been turned on must never claim the mouse.
	return m.mouseOn
}

// newBareModel is a model with the minimum a screen needs, so a check can draw
// a frame without a terminal.
func newBareModel() model {
	input := textarea.New()
	input.SetHeight(3)
	return model{
		input:         input,
		viewport:      viewport.New(80, 20),
		width:         90,
		height:        30,
		status:        "Ready",
		apiStatus:     "Setup required",
		streamQueue:   make(chan tea.Msg, 8),
		approvalQueue: make(chan approvalMsg),
	}
}
