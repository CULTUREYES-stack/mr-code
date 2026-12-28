package daemon

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPairCodeSingleUse(t *testing.T) {
	pm := NewPairManager(nil)
	code, err := pm.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("code %q is not 6 digits", code)
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			t.Fatalf("code %q has non-digit %q", code, r)
		}
	}
	if err := pm.Check(code, ""); err != nil {
		t.Fatalf("first Check(%q): %v", code, err)
	}
	// The same code can never be used again.
	if err := pm.Check(code, ""); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("second Check(%q) = %v, want expired", code, err)
	}
}

func TestPairCodeWrong(t *testing.T) {
	pm := NewPairManager(nil)
	code, _ := pm.Issue()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if err := pm.Check(wrong, ""); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("Check(wrong) = %v, want ErrWrongCode", err)
	}
	// A wrong try does not consume the code.
	if err := pm.Check(code, ""); err != nil {
		t.Fatalf("Check(right after wrong): %v", err)
	}
}

func TestPairCodeExpires(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pm := NewPairManager(func() time.Time { return now })
	code, err := pm.Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	now = now.Add(PairCodeTTL - time.Second)
	if err := pm.Check("x", ""); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("just before its end the code is already gone: %v", err)
	}
	now = now.Add(2 * time.Second)
	if err := pm.Check(code, ""); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("Check(expired) = %v, want ErrCodeExpired", err)
	}
}

func TestPairNoCodeIssuedIsExpired(t *testing.T) {
	pm := NewPairManager(nil)
	if err := pm.Check("123456", ""); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("Check with no code = %v, want ErrCodeExpired", err)
	}
}

func TestPairRateLimitAfterFiveWrongTries(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	pm := NewPairManager(func() time.Time { return now })
	code, _ := pm.Issue()
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 1; i <= PairMaxWrong; i++ {
		if err := pm.Check(wrong, ""); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("try %d = %v, want ErrWrongCode", i, err)
		}
		now = now.Add(time.Second)
	}
	// Even the right code is refused while rate limited.
	if err := pm.Check(code, ""); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("Check(right while limited) = %v, want ErrRateLimited", err)
	}
	// After the 60 s window passes, the right code works again.
	now = now.Add(PairWrongWindow)
	if err := pm.Check(code, ""); err != nil {
		t.Fatalf("Check(right after window) = %v", err)
	}
}

func TestPairIssuingNewCodeInvalidatesOld(t *testing.T) {
	pm := NewPairManager(nil)
	first, _ := pm.Issue()
	second, _ := pm.Issue()
	if first != second {
		if err := pm.Check(first, ""); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("old code = %v, want wrong", err)
		}
	}
	if err := pm.Check(second, ""); err != nil {
		t.Fatalf("new code: %v", err)
	}
}

// pairedDaemon starts a real daemon in a temp folder and returns the paired
// cookie value obtained through the real HTTP pairing endpoint.
func pairedDaemon(t *testing.T) (*Daemon, *httptest.Server, string, string) {
	t.Helper()
	return pairedDaemonWith(t, nil)
}

func pairedDaemonWith(t *testing.T, opt *Options) (*Daemon, *httptest.Server, string, string) {
	t.Helper()
	d := startTestDaemon(t, opt)
	code, err := d.PairManager().Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)

	body, _ := json.Marshal(map[string]string{"code": code})
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/pair status = %d, want 200", resp.StatusCode)
	}
	cookies := resp.Cookies()
	var tok *http.Cookie
	for _, c := range cookies {
		if c.Name == CookieName {
			tok = c
		}
	}
	if tok == nil {
		t.Fatalf("pair response set no %s cookie (got %d cookies)", CookieName, len(cookies))
	}
	return d, srv, tok.Value, code
}

func TestPairHTTPErrorCodes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	d := startTestDaemon(t, &Options{Now: func() time.Time { return now }})
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)

	post := func(code string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"code": code})
		resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatalf("POST /api/pair: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out["error"]
	}

	code, err := d.PairManager().Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	// The wrong tries are just wrong; the next one, right or not, is held.
	for i := 1; i <= PairMaxWrong; i++ {
		status, e := post(wrong)
		now = now.Add(time.Second)
		if status != http.StatusBadRequest || e != "wrong" {
			t.Fatalf("wrong try %d: status=%d error=%q, want 400 wrong", i, status, e)
		}
	}
	status, e := post(code)
	if status != http.StatusTooManyRequests || e != "rate_limited" {
		t.Fatalf("after 5 wrong: status=%d error=%q, want 429 rate_limited", status, e)
	}
	// Let the window pass; an expired code reports expired.
	now = now.Add(PairWrongWindow)
	now = now.Add(PairCodeTTL + time.Second)
	status, e = post(code)
	if status != http.StatusGone || e != "expired" {
		t.Fatalf("expired code: status=%d error=%q, want 410 expired", status, e)
	}
}

func TestPairCookieAndStoredState(t *testing.T) {
	d, _, token, _ := pairedDaemon(t)

	// state.json holds only the SHA-256 hash, never the raw token.
	raw, err := os.ReadFile(d.Store().StatePath())
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	if strings.Contains(string(raw), token) {
		t.Fatalf("state.json contains the raw token")
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("state.json is not JSON: %v", err)
	}
	if len(st.Devices) != 1 || st.Devices[0].TokenHash != HashToken(token) || st.TokenHash != "" {
		t.Fatalf("state.json devices = %+v (old tokenHash %q), want one device with the token hash", st.Devices, st.TokenHash)
	}
	if st.Devices[0].PairedAt == "" {
		t.Fatalf("state.json has no pairedAt")
	}

	// File is 0600, folder is 0700, the socket file 0600 (macOS and Linux;
	// Windows has no mode bits, so the permission checks are skipped there).
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(d.Store().StatePath())
	if err != nil {
		t.Fatalf("stat state.json: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("state.json mode = %o, want 600", perm)
	}
	di, err := os.Stat(d.Dir())
	if err != nil {
		t.Fatalf("stat state dir: %v", err)
	}
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Fatalf("state dir mode = %o, want 700", perm)
	}
	ci, err := os.Stat(d.Store().ConfigPath())
	if err != nil {
		t.Fatalf("stat config.json: %v", err)
	}
	if perm := ci.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.json mode = %o, want 600", perm)
	}
	// The bridge transport on unix is the socket file, mode 0600. On Windows
	// an AF_UNIX socket's mode is not reported, so only a socket transport
	// is checked here.
	if tr := bridgeAddr(d.Dir()); tr.Network == "unix" && runtime.GOOS != "windows" {
		si, err := os.Lstat(tr.Address)
		if err != nil {
			t.Fatalf("stat nod.sock: %v", err)
		}
		if perm := si.Mode().Perm(); perm != 0o600 {
			t.Fatalf("nod.sock mode = %o, want 600", perm)
		}
	}
}

// TestPairCookieAttributes inspects the Set-Cookie header on a real pairing.
func TestPairCookieAttributes(t *testing.T) {
	d := startTestDaemon(t, nil)
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)

	code, _ := d.PairManager().Issue()
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out map[string]bool
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || !out["ok"] {
		t.Fatalf("body ok = %v err=%v, want {ok:true}", out, err)
	}

	header := resp.Header.Get("Set-Cookie")
	lower := strings.ToLower(header)
	if !strings.HasPrefix(header, CookieName+"=") {
		t.Fatalf("Set-Cookie = %q, want prefix %s=", header, CookieName)
	}
	for _, attr := range []string{"httponly", "secure", "samesite=strict", "path=/"} {
		if !strings.Contains(lower, attr) {
			t.Fatalf("Set-Cookie %q missing %s", header, attr)
		}
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
		t.Fatalf("cookie attributes = %+v, want HttpOnly Secure SameSite=Strict Path=/", c)
	}
	if len(c.Value) != 64 {
		t.Fatalf("token length = %d, want 64 hex chars (32 bytes)", len(c.Value))
	}
	if !d.Store().VerifyToken(c.Value) {
		t.Fatalf("stored hash does not verify the issued token")
	}
}
