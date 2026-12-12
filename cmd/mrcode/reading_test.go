package main

import (
	"strings"
	"testing"
)

// TestRequestStatesReading covers 3.4: the model's first words are its reading
// of the request, and they appear in the header before any file changes.
func TestRequestStatesReading(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.apiStatus = "Connected"

	m.handleEvent(uiEvent{kind: "text", text: "The request is to add a greeting function. I will start by"})
	view := m.View()
	if !strings.Contains(view, "read:") {
		t.Fatalf("the reading is not shown in the header:\n%s", view)
	}
	if !strings.Contains(view, "The request is to add a greeting function") {
		t.Fatalf("the reading is not the model's own words:\n%s", view)
	}
}

// TestReadingClearsBetweenTurns covers the other side: an old reading must not
// sit in the header while a new request is being answered.
func TestReadingClearsBetweenTurns(t *testing.T) {
	m := testModel()
	m.width = 90
	m.reading = "an old reading"
	m.readingBuffer = "old buffer"
	m.resetReading()
	if m.reading != "" || m.readingBuffer != "" {
		t.Fatalf("a previous reading survived: %q / %q", m.reading, m.readingBuffer)
	}
}

func TestGreetingDoesNotSetWorkHeading(t *testing.T) {
	m := testModel()
	m.handleEvent(uiEvent{kind: "text", text: "Hi! Good to see you.\nI can help."})
	if m.reading != "" || !strings.Contains(m.View(), "Good to see you") {
		t.Fatal("the greeting belongs in chat, without a work heading")
	}
}
