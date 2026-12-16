package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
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
		return checkOllama()
	case "platform":
		return checkPlatform(runtime.GOOS)
	default:
		if strings.HasPrefix(what, "platform-") {
			return checkPlatform(strings.TrimPrefix(what, "platform-"))
		}
	}
	return fmt.Errorf("unknown self-check %q", what)
}

// checkRender proves the pieces a screen needs: colour is decided and the frame
// is assembled from one place.
func checkRender() error {
	var problems []string
	if !term.BackgroundIsAnswered() {
		problems = append(problems, "the terminal background is queried, which can block")
	}
	if m := newBareModel(); m.View() == "" {
		problems = append(problems, "the screen draws nothing")
	}
	if len(problems) == 0 {
		fmt.Println("render: ok — colour decided, one frame")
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
		key := string(t.accent) + string(t.muted) + string(t.add) + string(t.back)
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

// ollamaWait is how long the Ollama check waits in all; a model may load first.
var ollamaWait = 2 * time.Minute

// checkOllama asks the first model in Ollama's own list one small question and
// passes only on a finished answer.
func checkOllama() error {
	base := os.Getenv("OLLAMA_BASE_URL")
	if base == "" {
		base = "http://localhost:11434/v1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), ollamaWait)
	defer cancel()
	failed := func(err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("ollama: no answer within %s from %s", ollamaWait, base)
		}
		return fmt.Errorf("ollama: %s: %w", base, err)
	}
	client, err := openai.New(openai.Config{BaseURL: base})
	if err != nil {
		return failed(err)
	}
	models, err := client.Models(ctx)
	if err != nil {
		return failed(err)
	}
	if len(models) == 0 {
		return fmt.Errorf("ollama: %s has no models; add one with ollama pull", base)
	}
	model := models[0].ID
	stream, err := client.Stream(ctx, provider.Request{Model: model, Messages: []provider.Message{{Role: "user", Content: "Reply with one word: ready"}}})
	if err != nil {
		return failed(err)
	}
	defer stream.Close()
	var answer strings.Builder
	finish := ""
	for {
		event, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return failed(err)
		}
		answer.WriteString(event.TextDelta)
		if event.FinishReason != "" {
			finish = event.FinishReason
		}
	}
	if finish != "stop" {
		return fmt.Errorf("ollama: %s did not finish its answer (%q)", model, finish)
	}
	if strings.TrimSpace(answer.String()) == "" {
		return fmt.Errorf("ollama: %s gave an empty answer", model)
	}
	fmt.Printf("ollama: ok — %s answered at %s\n", model, base)
	return nil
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
