package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The daily note goes once a day, says only the version, the system and a
// random install number with its signature, tells the owner once, and sends
// nothing when it is off or the build has no secret.
func TestTheDailyNoteSaysLittleOnceADayAndCanBeTurnedOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("MRCODE_TELEMETRY", "")
	var mu sync.Mutex
	var notes []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var note map[string]string
		_ = json.NewDecoder(r.Body).Decode(&note)
		mu.Lock()
		notes = append(notes, note)
		mu.Unlock()
	}))
	defer server.Close()
	defer func(s, u string) { watchSecret, watchURL = s, u }(watchSecret, watchURL)
	watchSecret, watchURL = "", server.URL

	m := testModel()
	if cmd := m.usageNote(); cmd != nil || len(m.blocks) != 0 {
		t.Fatal("a build without the secret sent or said something")
	}

	watchSecret = "secret"
	if m.usageNote() != nil || len(notes) != 0 {
		t.Fatal("a note went before the owner could turn it off")
	}
	if len(m.blocks) == 0 || !strings.Contains(m.blocks[len(m.blocks)-1].body, "MRCODE_TELEMETRY=0") {
		t.Fatal("the owner was not told what is sent and how to turn it off")
	}
	cmd := m.usageNote() // the next start
	if cmd == nil {
		t.Fatal("no note")
	}
	cmd()
	if len(notes) != 1 {
		t.Fatalf("the next start sent %d notes", len(notes))
	}
	day := time.Now()
	sendUsageNote(day)
	if len(notes) != 1 {
		t.Fatalf("notes on one day: %d", len(notes))
	}
	note := notes[0]
	mac := hmac.New(sha256.New, []byte("secret"))
	mac.Write([]byte(note["install_id"]))
	if len(note) != 6 || note["product"] != "mrcode" || note["install_id"] == "" || note["token"] != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("the note: %v", note)
	}
	sendUsageNote(day.Add(24 * time.Hour))
	if len(notes) != 2 || notes[1]["install_id"] != note["install_id"] {
		t.Fatalf("the next day's note: %v", notes)
	}

	before := len(m.blocks)
	m.usageNote()
	if len(m.blocks) != before {
		t.Fatal("the owner was told twice")
	}

	setUsageNote(false)
	if m.usageNote() != nil {
		t.Fatal("the note went while it was off")
	}
	setUsageNote(true)
	t.Setenv("MRCODE_TELEMETRY", "0")
	if m.usageNote() != nil {
		t.Fatal("MRCODE_TELEMETRY=0 did not turn it off")
	}
}

// A note the counting side could not take goes again; one it has had enough of
// waits for the next day.
func TestAUsageNoteThatFailedGoesAgain(t *testing.T) {
	ownSettings(t)
	answers, came := []int{500, 429}, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(answers[min(came, 1)])
		came++
	}))
	defer server.Close()
	defer func(s, u string) { watchSecret, watchURL = s, u }(watchSecret, watchURL)
	watchSecret, watchURL = "secret", server.URL
	for range 3 {
		sendUsageNote(time.Now())
	}
	if came != 2 {
		t.Errorf("sent %d times", came)
	}
	m := testModel()
	m.headless = true
	if m.usageNote() != nil {
		t.Error("a run nobody watches sent a note")
	}
}
