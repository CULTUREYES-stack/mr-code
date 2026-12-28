package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The daily note: once a day Mr. Code tells Mr. Watch which version runs on
// which system, under a random install number made on this computer. Nothing
// else is sent: no code, chats, paths, names or keys. The owner turns it off
// in /settings, or with MRCODE_TELEMETRY=0.

// watchSecret signs the note. Release builds get it at build time; a build
// without it sends nothing.
var watchSecret = ""

var watchURL = "https://mrwatch.cultureyes.ae/v1/note"

func usageNotePath() string   { return filepath.Join(filepath.Dir(settingsPath()), "usage-note") }
func usageNoteSent() string   { return filepath.Join(filepath.Dir(settingsPath()), "usage-note-sent") }
func installIDPath() string   { return filepath.Join(filepath.Dir(settingsPath()), "install-id") }
func usageNoticePath() string { return filepath.Join(filepath.Dir(settingsPath()), "usage-note-told") }

const usageNotice = "Mr. Code sends one small note a day to count installs:\n" +
	"- the version, the system and its chip, and a random install number made on this computer\n" +
	"- no code, no chats, no paths, no names, no keys; the IP address is never kept\n" +
	"Turn it off in /settings → Daily usage note, or with MRCODE_TELEMETRY=0."

func usageNoteOn() bool {
	if v := strings.TrimSpace(os.Getenv("MRCODE_TELEMETRY")); v == "0" || strings.EqualFold(v, "off") || strings.EqualFold(v, "false") {
		return false
	}
	data, err := os.ReadFile(usageNotePath())
	return err != nil || strings.TrimSpace(string(data)) != "off"
}

func setUsageNote(on bool) error {
	return writeState(usageNotePath(), []byte(onOff(on)+"\n"), false)
}

// installID is this computer's random install number, made once.
func installID() string {
	if data, err := os.ReadFile(installIDPath()); err == nil && len(strings.TrimSpace(string(data))) >= 16 {
		return strings.TrimSpace(string(data))
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	id := hex.EncodeToString(b)
	_ = os.MkdirAll(filepath.Dir(installIDPath()), 0o700)
	if os.WriteFile(installIDPath(), []byte(id+"\n"), 0o600) != nil {
		return ""
	}
	return id
}

// usageNote tells the owner once what is sent, and sends nothing in that run:
// they can turn it off first. After that today's note goes in the background. It never holds the start or shows anything else.
func (m *model) usageNote() tea.Cmd {
	if watchSecret == "" || m.headless || settingsPath() == "" || !usageNoteOn() {
		return nil
	}
	if _, err := os.Stat(usageNoticePath()); err != nil {
		m.addBlock("notice", "Daily usage note", usageNotice)
		_ = os.MkdirAll(filepath.Dir(usageNoticePath()), 0o700)
		_ = os.WriteFile(usageNoticePath(), []byte(time.Now().Format(time.DateOnly)+"\n"), 0o600)
		return nil
	}
	// A window open for days sends each day's note too; one a day at most.
	noteLater.Do(func() {
		go func() {
			for range time.Tick(6 * time.Hour) {
				if usageNoteOn() {
					sendUsageNote(time.Now())
				}
			}
		}()
	})
	return func() tea.Msg {
		sendUsageNote(time.Now())
		return nil
	}
}

var noteLater sync.Once

func sendUsageNote(now time.Time) {
	today := now.UTC().Format(time.DateOnly)
	if data, err := os.ReadFile(usageNoteSent()); err == nil && strings.TrimSpace(string(data)) == today {
		return
	}
	id := installID()
	if id == "" {
		return
	}
	mac := hmac.New(sha256.New, []byte(watchSecret))
	mac.Write([]byte(id))
	body, _ := json.Marshal(map[string]string{
		"product":    "mrcode",
		"version":    strings.TrimPrefix(version, "v"),
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"install_id": id,
		"token":      hex.EncodeToString(mac.Sum(nil)),
	})
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(watchURL, "application/json", bytes.NewReader(body))
	if err != nil {
		return
	}
	resp.Body.Close()
	// Counted, or told to come back tomorrow: either way, today is done.
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusTooManyRequests {
		_ = os.WriteFile(usageNoteSent(), []byte(today+"\n"), 0o600)
	}
}

func (m *model) usageNoteMenu() {
	set := func(on bool) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			m.addBlock("notice", "Daily usage note", "Daily usage note: "+onOff(on)+"."+notKept(setUsageNote(on)))
			return nil
		}
	}
	m.openMenu("Daily usage note to Mr. Watch", []menuItem{
		{label: "On", detail: "once a day: version, system, chip and a random install number", current: usageNoteOn(), pick: set(true)},
		{label: "Off", detail: "nothing is sent", current: !usageNoteOn(), pick: set(false)},
	})
}
