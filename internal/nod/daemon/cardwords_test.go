package daemon

import (
	"bufio"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestApprovalCardWordsPhone: what the owner writes with an answer on the
// phone reaches the window beside it, only when there is something, and never
// with a key.
func TestApprovalCardWordsPhone(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	conn, bt, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := (&bridgeWriter{c: conn, token: bt}).write(`{"type":"hello","project":"p"}`); err != nil {
		t.Fatal(err)
	}
	until := func(ok func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the helper did not get there")
			}
		}
	}
	until(func() bool { return d.Snapshot().LinkAlive })
	lines := bufio.NewScanner(conn)
	for _, c := range []struct{ id, ask, text, want string }{
		{"a1", `"kind":"approve","field":{"placeholder":"Add your words"}`, " and use blue ", "and use blue"},
		{"a2", `"kind":"approve","field":{"placeholder":"Add your words"}`, "  ", ""},
		{"a3", `"kind":"plan","lasting":true,"field":{"placeholder":"Add your words"}`, "and use blue", "and use blue"},
		{"a4", `"kind":"secret","secret":"API_KEY","phoneKey":true`, "and use blue", ""},
	} {
		if _, err := conn.Write([]byte(`{"type":"ask","id":"` + c.id + `",` + c.ask + "}\n")); err != nil {
			t.Fatal(err)
		}
		until(func() bool { s := d.Snapshot(); return s.Ask != nil && s.Ask.ID == c.id })
		body, _ := json.Marshal(map[string]string{"session": onlySession(t, d), "id": c.id, "value": "v", "text": c.text})
		if status, out := postJSON(t, cookieClient(token), srv.URL+"/api/answer", string(body)); status != http.StatusOK {
			t.Fatalf("%s: %d %v", c.id, status, out)
		}
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if !lines.Scan() {
			t.Fatal(lines.Err())
		}
		var got map[string]any
		if err := json.Unmarshal(lines.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		text, there := got["text"]
		if got["id"] != c.id || got["value"] != "v" || there != (c.want != "") || there && text != c.want {
			t.Fatalf("%s: the window got %v, want the words %q", c.id, got, c.want)
		}
	}
}
