package main

import (
	"fmt"
	"os"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// demoModel is a screen filled with a realistic job, so the owner can look at the
// interface without connecting a model, spending a token, or reading a
// description of it. Nothing here is pushed, fetched or written: it is the real
// renderer, given real content.
func demoModel() model {
	m := model{
		root:          "~/projects/checkout",
		modelName:     "deepseek-chat",
		apiStatus:     "Connected",
		status:        "Ready",
		width:         92,
		height:        34,
		input:         textarea.New(),
		viewport:      viewport.New(92, 20),
		streamQueue:   make(chan tea.Msg, 8),
		approvalQueue: make(chan approvalMsg),
		mouseOn:       true,
	}
	m.input.Placeholder = "Ask for a change, or type / for commands…"
	m.input.ShowLineNumbers = false
	m.input.Prompt = "› "
	m.input.SetHeight(1)
	m.input.MaxHeight = 14
	m.input.Focus()
	m.blueprintLocked = true

	now := time.Now()
	// A short job, so the whole screen fits a normal terminal at once. A demo
	// that scrolls hides the very thing it is there to show.
	m.blocks = []transcriptBlock{
		{kind: "user", title: "You", body: "the discount is applied twice on the receipt", at: now.Add(-3 * time.Minute)},
		{kind: "assistant", title: "Mr. Code", body: "The request is to fix a discount applied twice.\n\nI will read the total and the receipt first.", at: now.Add(-3 * time.Minute)},
		{kind: "tool", title: stepTitle("read_file", []byte(`{"path":"cart.go"}`)), toolState: "Done", body: "func Total(lines []Line) int", started: now.Add(-2 * time.Minute), ended: now.Add(-2 * time.Minute)},
		{kind: "tool", title: stepTitle("run_command", []byte(`{"command":"go test ./..."}`)), toolState: "Failed",
			detail: "$ go test ./...  failed", open: true,
			body:    "--- FAIL: TestTotalAppliesDiscountOnce\n    cart_test.go:41: got 80, want 90",
			started: now.Add(-60 * time.Second), ended: now.Add(-60 * time.Second)},
		{kind: "assistant", title: "Mr. Code", body: "The test caught it: the discount is subtracted inside the loop. I will move it outside.", at: now.Add(-50 * time.Second)},
	}
	m.board = taskBoard{
		Total: 4, Proven: 2, Pending: true, Next: "3 Apply the discount once",
		Rows: []taskRow{
			{ID: "1", Name: "Read the cart", State: "proven", Passed: true, Check: "test -f cart.go"},
			{ID: "2", Name: "Total the lines", State: "proven", Passed: true, Check: "go test -run TestTotal"},
			{ID: "3", Name: "Apply the discount once", State: "pending", Note: "one subtraction, outside the loop", Check: "go test -run TestTotalAppliesDiscountOnce"},
			{ID: "4", Name: "Show the receipt", State: "waiting", Check: "go run . | grep -q Total"},
		},
	}
	m.workerRunning = true
	m.workerTask = "3"
	m.workerStarted = now.Add(-2 * time.Minute)
	m.reading = "fix a discount applied twice in the receipt"
	// The transcript is built from the blocks, exactly as the real app builds it.
	m.refreshTranscript()
	return m
}

// runDemo shows the interface until the owner quits. It is the same renderer the
// real app uses, so what is seen here is what work looks like.
func runDemo() error {
	m := demoModel()
	p := tea.NewProgram(&m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	return err
}

// printDemo renders the screen once, as plain text, for a pipe or a screenshot.
func printDemo() error {
	m := demoModel()
	fmt.Fprintln(os.Stdout, m.View())
	return nil
}
