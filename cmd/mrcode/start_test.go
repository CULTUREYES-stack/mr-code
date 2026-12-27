package main

import (
	"strings"
	"testing"
)

// TestStartCommand covers 5.1: one command tells the owner whether work can
// begin, and if not, the one step that is missing.
func TestStartCommand(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()

	// Nothing connected, no spec.
	m.modelName, m.client, m.apiStatus = "", nil, "Setup required"
	out := m.startSession()
	// The missing model is named, and the fix is always /connect.
	if !strings.Contains(out, "model") || !strings.Contains(out, "/connect") {
		t.Fatalf("start does not name the missing model and its fix:\n%s", out)
	}
	if !strings.Contains(out, "describe what you want") {
		t.Fatalf("start does not point at planning:\n%s", out)
	}

	// Connected, still no spec.
	withModel(t, &m)
	m.apiStatus = "Connected"
	out = m.startSession()
	if !strings.Contains(out, "Ready. Describe what you want in your own words.") {
		t.Fatalf("start does not say what is next:\n%s", out)
	}
}

// TestStartPointsAtTheCard covers the middle state: a draft exists and only
// approval is missing.
func TestStartPointsAtTheCard(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.modelName, m.baseURL, m.apiStatus = "test-model", "https://example.test/v1", "Connected"
	draftFor(t, &m, sampleDraft)

	out := m.startSession()
	if !strings.Contains(out, "waiting for your approval") {
		t.Fatalf("start did not name the waiting draft:\n%s", out)
	}
	if !strings.Contains(out, "/plan review") || !strings.Contains(out, "its number answers") {
		t.Fatalf("start did not point at the card:\n%s", out)
	}
}
