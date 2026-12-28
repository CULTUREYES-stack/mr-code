package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestProtectedRoutesRequireValidCookie(t *testing.T) {
	_, srv, token, _ := pairedDaemon(t)

	// (method, path, body) for every protected API route and the WebSocket.
	routes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/session", ""},
		{http.MethodPost, "/api/message", `{"session":"w1","text":"hello"}`},
		{http.MethodPost, "/api/answer", `{"session":"w1","id":"a1","value":"allow"}`},
		{http.MethodPost, "/api/unlink", `{}`},
		{http.MethodGet, "/ws", ""},
		{http.MethodGet, "/some/unknown/path", ""},
	}

	for _, rt := range routes {
		for _, tc := range []struct {
			name   string
			cookie *http.Cookie
		}{
			{"no cookie", nil},
			{"wrong cookie", &http.Cookie{Name: CookieName, Value: strings.Repeat("0", 64)}},
			{"empty cookie", &http.Cookie{Name: CookieName, Value: ""}},
			{"raw hash as cookie", &http.Cookie{Name: CookieName, Value: HashToken(token)}},
		} {
			req, err := http.NewRequest(rt.method, srv.URL+rt.path, strings.NewReader(rt.body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if rt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("%s %s (%s): %v", rt.method, rt.path, tc.name, err)
			}
			body := readAll(t, resp)
			if resp.StatusCode != http.StatusUnauthorized {
				resp.Body.Close()
				t.Fatalf("%s %s (%s): status = %d, want 401", rt.method, rt.path, tc.name, resp.StatusCode)
			}
			if !strings.Contains(body, `"unauthorized"`) {
				resp.Body.Close()
				t.Fatalf("%s %s (%s): body = %q, want error unauthorized", rt.method, rt.path, tc.name, body)
			}
			resp.Body.Close()
		}
	}

	// The WebSocket handshake itself is refused with 401, so no dial succeeds.
	for _, cookie := range []*http.Cookie{nil, {Name: CookieName, Value: "deadbeef"}} {
		var hdr http.Header
		if cookie != nil {
			hdr = http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}}
		}
		c, resp, err := websocket.Dial(context.Background(), srv.URL+"/ws", &websocket.DialOptions{HTTPHeader: hdr})
		if err == nil {
			c.CloseNow()
			t.Fatalf("WS dial with invalid cookie succeeded")
		}
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("WS dial with invalid cookie: response = %+v, want 401", resp)
		}
	}
}

func TestPublicRoutesDoNotRequireCookie(t *testing.T) {
	d, srv, _, _ := pairedDaemon(t)

	// The app shell (and its public assets) serve without a cookie.
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body := readAll(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(body, "Nod") {
		t.Fatalf("GET / body = %q, want the Nod shell", body)
	}

	// Everything the page needs before pairing is served.
	for _, path := range []string{"/app.js", "/app.css", "/manifest.webmanifest", "/icons/icon-192.png"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
		}
	}

	// /api/pair is public: a wrong code gets a real pairing error, not 401.
	code, _ := d.PairManager().Issue()
	bodyJSON := `{"code":"` + wrongCode(code) + `"}`
	resp, err = http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(bodyJSON))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	body = readAll(t, resp)
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		t.Fatalf("POST /api/pair answered 401 without a cookie")
	}
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"wrong"`) {
		t.Fatalf("POST /api/pair wrong code: status=%d body=%q, want 400 wrong", resp.StatusCode, body)
	}
}

func TestValidCookieGetsThrough(t *testing.T) {
	_, srv, token, _ := pairedDaemon(t)
	for _, path := range []string{"/api/session"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: token})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s with valid cookie = %d, want 200", path, resp.StatusCode)
		}
	}
}

func wrongCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return sb.String()
}

// A page of another site, open in the phone's own browser with its cookie,
// gets nowhere; a wrong method and a body too large are refused.
func TestForeignPagesAndOddRequestsAreRefused(t *testing.T) {
	_, srv, token, _ := pairedDaemon(t)
	dial := func(origin string) (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		c, resp, err := websocket.Dial(ctx, srv.URL+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {CookieName + "=" + token}, "Origin": {origin}}})
		if err == nil {
			c.CloseNow()
		}
		return resp.StatusCode, err
	}
	if status, err := dial("http://evil.example"); err == nil || status != http.StatusForbidden {
		t.Errorf("a foreign page: %d %v", status, err)
	}
	if _, err := dial(srv.URL); err != nil {
		t.Errorf("the page itself: %v", err)
	}
	client := cookieClient(token)
	for path, size := range map[string]int{"/api/answer": maxJSONBody, "/api/message": maxImageBody} {
		if status, _ := getJSON(t, client, srv.URL+path); status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d", path, status)
		}
		if status, _ := postJSON(t, client, srv.URL+path, `{"session":"1","id":"1","value":"x","text":"`+strings.Repeat("x", size)+`"}`); status != http.StatusBadRequest {
			t.Errorf("%s with too much: %d", path, status)
		}
	}
	r := httptest.NewRequest("POST", "/api/pair", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	if got := sender(r); got != "127.0.0.1" {
		t.Errorf("a browser on this computer comes from %q", got)
	}
}
