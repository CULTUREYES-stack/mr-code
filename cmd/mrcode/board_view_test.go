package main

import (
	"strings"
	"testing"
)

// TestTaskBoard covers 2.1: the owner sees every task, the open one with its
// note, and the count from the evaluator.
func TestTaskBoard(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blueprintLocked = true
	m.board = taskBoard{
		Total:   3,
		Built:   1,
		Next:    "2 Second task",
		Pending: true,
		Rows: []taskRow{
			{ID: "1", Name: "First task", State: "built", Passed: true, Check: "test -f a.txt"},
			{ID: "2", Name: "Second task", State: "open", Note: "keep it simple", Check: "go test"},
			{ID: "3", Name: "Third task", State: "waiting", Check: "go build"},
		},
	}
	view := strings.Join(m.boardView(m.board, 78), "\n")
	// A waiting task is a dim row above the one it waits for. The words "waits
	// for" were removed because they cost a row on every waiting task.
	for _, want := range []string{"✓", "1/3 built", "Second task", "keep it simple", "Third task"} {
		if !strings.Contains(view, want) {
			t.Fatalf("board missing %q:\n%s", want, view)
		}
	}
}

// TestHeaderShowsJob covers 2.2: the header carries the proven count, not the
// word "locked".
func TestHeaderShowsJob(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blueprintLocked = true
	m.apiStatus = "Connected"
	m.board = taskBoard{Total: 4, Built: 2, Pending: true}
	view := m.View()
	if !strings.Contains(view, "2/4 built") {
		t.Fatalf("header does not show the job:\n%s", view)
	}
	if header, _, _ := strings.Cut(view, "\n"); strings.Contains(header, "locked") {
		t.Fatalf("header says locked: %q", header)
	}
}

// A task that passed before and broke says so; one set aside says why.
func TestBrokenAndSetAsideTasksAreVisible(t *testing.T) {
	m := testModel()
	m.width = 80
	m.board = taskBoard{Total: 2, Built: 0, Rows: []taskRow{
		{ID: "1", Name: "First", State: "reopened", Check: "test -f a.txt"},
		{ID: "2", Name: "Second", State: "aside", Tries: 2, Why: "b.txt is missing", Check: "test -f b.txt"},
	}}
	view := strings.Join(m.boardView(m.board, 78), "\n")
	if !strings.Contains(view, "broke") || !strings.Contains(view, "open · failed 2 times") || !strings.Contains(view, "b.txt is missing") {
		t.Fatalf("a broken or set-aside task must say so:\n%s", view)
	}
}
