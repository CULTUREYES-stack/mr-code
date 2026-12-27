package tailscale_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
)

// fakeTailscaleSource is a tiny Go program standing in for the Tailscale CLI
// on every system (macOS, Linux and Windows need no POSIX sh). It records
// each call in calls.log next to its own executable and answers like the
// real CLI:
//
//	funnel --bg <port>   prints an approval message (or FAKE_TS_FUNNEL_FAIL
//	                     text on stderr and exits 1 when that env var is set)
//	status --json        prints FAKE_TS_STATUS_JSON
//
// Any funnel call succeeds, which is what makes a second call succeed
// (Funnel enabling is idempotent).
const fakeTailscaleSource = `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	dir := filepath.Dir(exe)
	args := os.Args[1:]
	if f, err := os.OpenFile(filepath.Join(dir, "calls.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(strings.Join(args, " ") + "\n")
		_ = f.Close()
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: tailscale funnel --bg <port> | status --json")
		os.Exit(2)
	}
	switch args[0] {
	case "funnel":
		if fail := os.Getenv("FAKE_TS_FUNNEL_FAIL"); fail != "" {
			fmt.Fprintln(os.Stderr, fail)
			os.Exit(1)
		}
		if strings.Join(args[1:], " ") == "status --json" {
			fmt.Println(os.Getenv("FAKE_TS_FUNNEL_JSON"))
			return
		}
		if strings.Join(args[1:], " ") == "--https=443 off" {
			return
		}
		if len(args) != 3 || args[1] != "--bg" || args[2] == "" {
			fmt.Fprintln(os.Stderr, "usage: tailscale funnel --bg <port>")
			os.Exit(2)
		}
		fmt.Print("Available on the internet:\n\nhttps://fake.tailnet.ts.net/\n")
	case "status":
		if len(args) != 2 || args[1] != "--json" {
			fmt.Fprintln(os.Stderr, "status wants --json")
			os.Exit(2)
		}
		fmt.Println(os.Getenv("FAKE_TS_STATUS_JSON"))
	default:
		fmt.Fprintf(os.Stderr, "unexpected arguments: %s\n", strings.Join(args, " "))
		os.Exit(2)
	}
}
`

// fakeBinary is the fake CLI built once for all tests, with the go command on
// this machine; each test copies it into its own temp dir so calls.log is
// per test.
var (
	fakeBinaryOnce sync.Once
	fakeBinaryPath string
	fakeBinaryErr  error
)

func buildFakeTailscale(t *testing.T) string {
	t.Helper()
	fakeBinaryOnce.Do(func() {
		srcDir, err := os.MkdirTemp("", "fts-src-")
		if err != nil {
			fakeBinaryErr = err
			return
		}
		defer os.RemoveAll(srcDir)
		if err := os.WriteFile(filepath.Join(srcDir, "fake.go"), []byte(fakeTailscaleSource), 0o644); err != nil {
			fakeBinaryErr = err
			return
		}
		out := filepath.Join(srcDir, "tailscale")
		if runtime.GOOS == "windows" {
			out += ".exe"
		}
		cmd := exec.Command("go", "build", "-o", out, "fake.go")
		cmd.Dir = srcDir
		if o, err := cmd.CombinedOutput(); err != nil {
			fakeBinaryErr = fmt.Errorf("build fake tailscale: %v\n%s", err, o)
			return
		}
		data, err := os.ReadFile(out)
		if err != nil {
			fakeBinaryErr = err
			return
		}
		binDir, err := os.MkdirTemp("", "fts-bin-")
		if err != nil {
			fakeBinaryErr = err
			return
		}
		built := filepath.Join(binDir, filepath.Base(out))
		if err := os.WriteFile(built, data, 0o755); err != nil {
			fakeBinaryErr = err
			return
		}
		fakeBinaryPath = built
	})
	if fakeBinaryErr != nil {
		t.Fatalf("%v", fakeBinaryErr)
	}
	return fakeBinaryPath
}

// fakeTailscale writes a small Go program named `tailscale` (tailscale.exe
// on Windows) into a fresh temp dir and returns its path. It records each
// call in calls.log next to itself and answers like the real CLI (see
// fakeTailscaleSource). The fake accepts any funnel call, which is what
// makes a second call succeed (Funnel enabling is idempotent).
func fakeTailscale(t *testing.T, dnsName string) (dir, script string) {
	t.Helper()
	built := buildFakeTailscale(t)
	dir, err := os.MkdirTemp(tempRoot(), "fts-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	script = filepath.Join(dir, filepath.Base(built))
	data, err := os.ReadFile(built)
	if err != nil {
		t.Fatalf("read fake tailscale: %v", err)
	}
	if err := os.WriteFile(script, data, 0o755); err != nil {
		t.Fatalf("write fake tailscale: %v", err)
	}
	t.Setenv("FAKE_TS_STATUS_JSON", fmt.Sprintf(`{"Self":{"DNSName":"%s."}}`, dnsName))
	t.Setenv(tailscale.BinEnv, script)
	return dir, script
}

// tempRoot is where short temp folders go: /tmp on macOS and Linux (macOS
// caps unix socket paths at about 104 bytes), the system default on Windows.
func tempRoot() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

// calls returns the lines the fake CLI was invoked with.
func calls(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read calls.log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestDetectFindsTailscaleOnPath(t *testing.T) {
	// Make sure a real Tailscale on this computer cannot answer the missing
	// cases: unset the pin (restored after the test) and use a fresh PATH.
	unsetBin(t)

	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	name := "tailscale"
	if runtime.GOOS == "windows" {
		name = "tailscale.exe"
		// A file without .exe is not run on Windows, whatever its name.
		if err := os.WriteFile(filepath.Join(binDir, "tailscale"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok := tailscale.Detect(); ok && strings.HasPrefix(got, binDir) {
			t.Fatalf("Detect accepted a non-executable tailscale at %s", got)
		}
	} else {
		// A non-executable file with the name does not count.
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(`#!/bin/sh`), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, ok := tailscale.Detect(); ok && strings.HasPrefix(got, binDir) {
			t.Fatalf("Detect accepted a non-executable tailscale at %s", got)
		}
	}

	path := filepath.Join(binDir, name)
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	got, ok := tailscale.Detect()
	if !ok || got != path {
		t.Fatalf("Detect = (%q, %v), want (%q, true)", got, ok, path)
	}
}

// TestDetectFindsTailscaleInProgramFiles: on Windows the CLI installs to
// Program Files\Tailscale\tailscale.exe and is not always on PATH.
func TestDetectFindsTailscaleInProgramFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows install folders only exist on Windows")
	}
	unsetBin(t)
	t.Setenv("PATH", t.TempDir())
	pf := t.TempDir()
	t.Setenv("ProgramFiles", pf)
	t.Setenv("ProgramFiles(x86)", t.TempDir())
	dir := filepath.Join(pf, "Tailscale")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tailscale.exe")
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, ok := tailscale.Detect()
	if !ok || !strings.EqualFold(got, path) {
		t.Fatalf("Detect = (%q, %v), want (%q, true)", got, ok, path)
	}
}

// unsetBin removes NOD_TAILSCALE_BIN for one test and restores it after.
func unsetBin(t *testing.T) {
	t.Helper()
	old, had := os.LookupEnv(tailscale.BinEnv)
	os.Unsetenv(tailscale.BinEnv)
	t.Cleanup(func() {
		if had {
			os.Setenv(tailscale.BinEnv, old)
		}
	})
}

func TestDetectMissing(t *testing.T) {
	t.Setenv(tailscale.BinEnv, "")
	t.Setenv("PATH", t.TempDir())
	if got, ok := tailscale.Detect(); ok || got != "" {
		t.Fatalf("Detect with an empty pin = (%q, %v), want (\"\", false)", got, ok)
	}
	if _, err := tailscale.EnableFunnel(8790); err == nil {
		t.Fatalf("EnableFunnel succeeded without Tailscale installed")
	}
	if _, err := tailscale.Setup(t.Context(), 8790); err != tailscale.ErrMissing {
		t.Fatalf("Setup without Tailscale = %v, want ErrMissing", err)
	}
	// The hint is the one plain line the terminal and the link card show.
	if tailscale.InstallHint != "To reach it from the internet, install Tailscale (free) — nod will walk you through it: run /remote-control again after." {
		t.Fatalf("InstallHint changed: %q", tailscale.InstallHint)
	}
}

func TestEnableFunnelInvokesFunnelAndParsesDNSName(t *testing.T) {
	dir, _ := fakeTailscale(t, "my-mac.tail1234.ts.net")
	url, err := tailscale.EnableFunnel(8790)
	if err != nil {
		t.Fatalf("EnableFunnel: %v", err)
	}
	if url != "https://my-mac.tail1234.ts.net" {
		t.Fatalf("url = %q, want https://my-mac.tail1234.ts.net (trailing dot stripped)", url)
	}
	got := calls(t, dir)
	if len(got) != 2 || got[0] != "funnel --bg 8790" || got[1] != "status --json" {
		t.Fatalf("calls = %q, want [funnel --bg 8790, status --json]", got)
	}
}

func TestEnableFunnelIsIdempotent(t *testing.T) {
	dir, _ := fakeTailscale(t, "my-mac.tail1234.ts.net")
	first, err := tailscale.EnableFunnel(8790)
	if err != nil {
		t.Fatalf("first EnableFunnel: %v", err)
	}
	second, err := tailscale.EnableFunnel(8790)
	if err != nil {
		t.Fatalf("second EnableFunnel: %v", err)
	}
	if first != second || second != "https://my-mac.tail1234.ts.net" {
		t.Fatalf("urls %q then %q, want the same https address", first, second)
	}
	got := calls(t, dir)
	if len(got) != 4 || got[0] != "funnel --bg 8790" || got[2] != "funnel --bg 8790" {
		t.Fatalf("calls = %q, want funnel called twice with the same port", got)
	}
}

func TestEnableFunnelDifferentPort(t *testing.T) {
	dir, _ := fakeTailscale(t, "box.tail.ts.net")
	if _, err := tailscale.EnableFunnel(18790); err != nil {
		t.Fatalf("EnableFunnel: %v", err)
	}
	got := calls(t, dir)
	if len(got) == 0 || got[0] != "funnel --bg 18790" {
		t.Fatalf("calls = %q, want funnel --bg 18790", got)
	}
}

func TestEnableFunnelParsesTrailingDotAndWhitespace(t *testing.T) {
	// A DNSName with a trailing dot and surrounding spaces still yields a
	// clean https origin.
	_, _ = fakeTailscale(t, "box.tail.ts.net.")
	t.Setenv("FAKE_TS_STATUS_JSON", `{"Self":{"DNSName":"  box.tail.ts.net.  "}}`)
	url, err := tailscale.EnableFunnel(8790)
	if err != nil {
		t.Fatalf("EnableFunnel: %v", err)
	}
	if url != "https://box.tail.ts.net" {
		t.Fatalf("url = %q, want https://box.tail.ts.net", url)
	}
}

func TestEnableFunnelReportsFunnelFailurePlainly(t *testing.T) {
	_, _ = fakeTailscale(t, "box.tail.ts.net")
	t.Setenv("FAKE_TS_FUNNEL_FAIL", "Tailscale is stopped")
	url, err := tailscale.EnableFunnel(8790)
	if err == nil {
		t.Fatalf("EnableFunnel succeeded when funnel failed; url=%q", url)
	}
	if !strings.Contains(err.Error(), "Tailscale is stopped") {
		t.Fatalf("error = %q, want the CLI's own stderr included", err)
	}
	if !strings.Contains(err.Error(), "8790") {
		t.Fatalf("error = %q, want the port named", err)
	}
}

func TestEnableFunnelRejectsStatusWithoutDNSName(t *testing.T) {
	_, _ = fakeTailscale(t, "box.tail.ts.net")
	t.Setenv("FAKE_TS_STATUS_JSON", `{"Self":{"DNSName":""}}`)
	if _, err := tailscale.EnableFunnel(8790); err == nil || !strings.Contains(err.Error(), "DNS name") {
		t.Fatalf("EnableFunnel with empty DNSName = %v, want a plain error naming the DNS name", err)
	}
	t.Setenv("FAKE_TS_STATUS_JSON", `not json`)
	if _, err := tailscale.EnableFunnel(8790); err == nil || !strings.Contains(err.Error(), "tailscale status") {
		t.Fatalf("EnableFunnel with bad JSON = %v, want a plain status error", err)
	}
}

func TestEnableFunnelRejectsBadPort(t *testing.T) {
	_, _ = fakeTailscale(t, "box.tail.ts.net")
	for _, p := range []int{0, -1, 70000} {
		if _, err := tailscale.EnableFunnel(p); err == nil {
			t.Fatalf("EnableFunnel(%d) succeeded, want invalid port error", p)
		}
	}
	if got := calls(t, filepath.Dir(mustDetect(t))); len(got) != 0 {
		t.Fatalf("bad port still ran the CLI: %q", got)
	}
}

func mustDetect(t *testing.T) string {
	t.Helper()
	p, ok := tailscale.Detect()
	if !ok {
		t.Fatal("Detect did not find the fake CLI")
	}
	return p
}

func TestSetupMissingReturnsErrMissingAndHint(t *testing.T) {
	t.Setenv(tailscale.BinEnv, "")
	t.Setenv("PATH", t.TempDir())
	_, err := tailscale.Setup(t.Context(), 8790)
	if err != tailscale.ErrMissing {
		t.Fatalf("Setup = %v, want ErrMissing", err)
	}
	if !strings.Contains(tailscale.InstallHint, "To reach it from the internet, install Tailscale (free)") ||
		!strings.Contains(tailscale.InstallHint, "run /remote-control again after") {
		t.Fatalf("InstallHint = %q", tailscale.InstallHint)
	}
	if local := tailscale.LocalURL(8790); local != "http://127.0.0.1:8790" {
		t.Fatalf("LocalURL = %q", local)
	}
}

func TestSetupWithFakeTailscale(t *testing.T) {
	dir, _ := fakeTailscale(t, "mac.tail9999.ts.net")
	url, err := tailscale.Setup(t.Context(), 8790)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if url != "https://mac.tail9999.ts.net" {
		t.Fatalf("url = %q", url)
	}
	if got := calls(t, dir); len(got) != 2 || got[0] != "funnel --bg 8790" {
		t.Fatalf("calls = %q", got)
	}
}

// --- daemon-level: ensure-link over the real unix socket ---------------------

// shortTempDir is a temp folder with a path short enough for a unix socket
// on macOS (about 104 bytes); t.TempDir() under /var/folders is too long.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(tempRoot(), "nodts-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type linkReply struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
	Paired    bool   `json:"paired"`
	Mode      string `json:"mode"`
	Reason    string `json:"reason"`
}

// ensureLink dials the daemon's unix socket with a raw client, sends
// ensure-link and returns the decoded link reply.
// firstLineToken writes NDJSON lines like Mr. Code's bridge: the transport
// token rides on the first line when the transport has one (loopback TCP on
// Windows without AF_UNIX).
type firstLineToken struct {
	c     net.Conn
	token string
	sent  bool
}

func (w firstLineToken) write(line string) error {
	if w.token != "" && !w.sent {
		w.sent = true
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			m["token"] = w.token
			if data, err := json.Marshal(m); err == nil {
				line = string(data)
			}
		}
	}
	_, err := w.c.Write([]byte(line + "\n"))
	return err
}

// dialDaemon opens a raw bridge connection to the daemon's transport (the
// unix socket, or loopback TCP with the bridge.json token on Windows without
// AF_UNIX).
func dialDaemon(t *testing.T, d *daemon.Daemon) (net.Conn, firstLineToken) {
	t.Helper()
	conn, token, err := daemon.DialBridge(d.Dir())
	if err != nil {
		t.Fatalf("dial %s: %v", d.SocketPath(), err)
	}
	return conn, firstLineToken{c: conn, token: token}
}

// ensureLink dials the daemon's bridge with a raw client, sends
// ensure-link and returns the decoded link reply.
func ensureLink(t *testing.T, d *daemon.Daemon) linkReply {
	t.Helper()
	conn, w := dialDaemon(t, d)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err := w.write(`{"type":"ensure-link"}`); err != nil {
		t.Fatalf("write ensure-link: %v", err)
	}
	sc := bufio.NewScanner(conn)
	if !sc.Scan() {
		t.Fatalf("no link reply: %v", sc.Err())
	}
	var link linkReply
	if err := json.Unmarshal(sc.Bytes(), &link); err != nil {
		t.Fatalf("link reply %q: %v", sc.Text(), err)
	}
	return link
}

func readConfig(t *testing.T, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("config.json: %v", err)
	}
	return cfg
}

// freePort reserves a loopback port and returns its number. The daemon under
// test is started on it explicitly so its bound port equals the port
// config.json names: Funnel is only turned on for that configured port.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func startDaemon(t *testing.T) *daemon.Daemon {
	t.Helper()
	d, err := daemon.Start(daemon.Options{Dir: shortTempDir(t), Port: freePort(t)})
	if err != nil {
		t.Fatalf("daemon.Start: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("daemon.Close: %v", err)
		}
	})
	return d
}

func TestEnsureLinkWithTailscaleReturnsURLAndSavesIt(t *testing.T) {
	dir, _ := fakeTailscale(t, "mac.tail9999.ts.net")
	d := startDaemon(t)

	link := ensureLink(t, d)
	if link.Type != "link" {
		t.Fatalf("type = %q, want link", link.Type)
	}
	if link.URL != "https://mac.tail9999.ts.net" {
		t.Fatalf("url = %q, want https://mac.tail9999.ts.net", link.URL)
	}
	if link.Mode != "ready" {
		t.Fatalf("mode = %q, want ready with a fake tailscale on PATH", link.Mode)
	}
	if link.Reason != "" {
		t.Fatalf("reason = %q, want empty when ready", link.Reason)
	}
	if link.Paired {
		t.Fatalf("paired = true before any pairing")
	}
	if len(link.Code) != 6 {
		t.Fatalf("code = %q, want 6 digits", link.Code)
	}
	for _, r := range link.Code {
		if r < '0' || r > '9' {
			t.Fatalf("code = %q has non-digit %q", link.Code, r)
		}
	}
	if link.ExpiresIn != 600 {
		t.Fatalf("expiresIn = %d, want 600", link.ExpiresIn)
	}

	// Funnel was turned on for the daemon's bound port, which is the port
	// config.json names (to start on a port OTHER than the configured one
	// would leave Funnel pointing at the wrong service).
	got := calls(t, dir)
	wantFunnel := fmt.Sprintf("funnel --bg %d", d.Port())
	if len(got) != 2 || got[0] != wantFunnel || got[1] != "status --json" {
		t.Fatalf("tailscale calls = %q, want [%s, status --json]", got, wantFunnel)
	}
	cfg := readConfig(t, d.Dir())
	if int(cfg["port"].(float64)) != d.Port() {
		t.Fatalf("config port %v differs from bound port %d", cfg["port"], d.Port())
	}

	// config.json now holds the public address alongside the port.
	if cfg["public_url"] != "https://mac.tail9999.ts.net" {
		t.Fatalf("config.json public_url = %v, want the https address", cfg["public_url"])
	}
	if d.Store().PublicURL() != "https://mac.tail9999.ts.net" {
		t.Fatalf("store PublicURL = %q", d.Store().PublicURL())
	}

	// The code from ensure-link pairs a phone through the real HTTP endpoint.
	code := link.Code
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, err := postJSON(fmt.Sprintf("http://127.0.0.1:%d/api/pair", d.Port()), string(body))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("pair with ensure-link code = %d, want 200", resp.StatusCode)
	}

	// Once paired, ensure-link says so and still gives a fresh code, so
	// one more phone can pair.
	second := ensureLink(t, d)
	if !second.Paired {
		t.Fatalf("second ensure-link paired = false, want true")
	}
	if second.Code == "" {
		t.Fatalf("second ensure-link gave no code while paired")
	}
	if second.URL != "https://mac.tail9999.ts.net" || second.Mode != "ready" || second.Reason != "" {
		t.Fatalf("second ensure-link = %+v, want the same https url, mode ready and no reason", second)
	}
}

func TestEnsureLinkWithoutTailscaleSaysMissingAndStillIssuesCode(t *testing.T) {
	// No real Tailscale may answer: pin the env empty and clear PATH of it.
	t.Setenv(tailscale.BinEnv, "")
	t.Setenv("PATH", t.TempDir())
	d := startDaemon(t)

	link := ensureLink(t, d)
	if link.Type != "link" {
		t.Fatalf("type = %q, want link", link.Type)
	}
	if link.Mode != "missing" {
		t.Fatalf("mode = %q without Tailscale on PATH, want missing", link.Mode)
	}
	if link.Reason != "" {
		t.Fatalf("reason = %q when Tailscale is missing, want empty", link.Reason)
	}
	if link.URL != "" {
		t.Fatalf("url = %q, want empty when no Tailscale and no saved public_url", link.URL)
	}
	if link.Paired {
		t.Fatalf("paired = true before any pairing")
	}
	if len(link.Code) != 6 {
		t.Fatalf("code = %q, want a 6-digit code even without Tailscale", link.Code)
	}
	if link.ExpiresIn != 600 {
		t.Fatalf("expiresIn = %d, want 600", link.ExpiresIn)
	}
	// No public_url was invented in config.json.
	cfg := readConfig(t, d.Dir())
	if _, ok := cfg["public_url"]; ok {
		t.Fatalf("config.json gained public_url %v without Tailscale", cfg["public_url"])
	}
}

func TestEnsureLinkTailscaleFunnelFailsFallsBack(t *testing.T) {
	// Tailscale is installed but Funnel cannot be turned on: with no saved
	// address the reply says the internet link is missing, and still codes.
	_, _ = fakeTailscale(t, "mac.tail9999.ts.net")
	t.Setenv("FAKE_TS_FUNNEL_FAIL", "funnel is not enabled for this tailnet")
	d := startDaemon(t)

	link := ensureLink(t, d)
	if link.Mode != "funnel_failed" {
		t.Fatalf("mode = %q after a Funnel failure, want funnel_failed", link.Mode)
	}
	if !strings.Contains(link.Reason, "funnel is not enabled for this tailnet") {
		t.Fatalf("reason = %q, want the CLI's own one-line error", link.Reason)
	}
	if strings.ContainsAny(link.Reason, "\n\r") {
		t.Fatalf("reason = %q, want one line", link.Reason)
	}
	if link.URL != "" {
		t.Fatalf("url = %q, want empty", link.URL)
	}
	if len(link.Code) != 6 {
		t.Fatalf("code = %q, want a 6-digit code", link.Code)
	}

	// With a saved public_url from an earlier setup, a Funnel failure still
	// says funnel_failed with the reason (the link card then tells the owner to
	// turn Funnel on); the saved address stays in config.json.
	if err := d.Store().SetPublicURL("https://saved.tail.ts.net"); err != nil {
		t.Fatalf("SetPublicURL: %v", err)
	}
	again := ensureLink(t, d)
	if again.Mode != "funnel_failed" || again.URL != "" || !strings.Contains(again.Reason, "funnel is not enabled for this tailnet") {
		t.Fatalf("reply with saved url and a failing Funnel = %+v, want mode funnel_failed, empty url and the CLI's reason", again)
	}
	if d.Store().PublicURL() != "https://saved.tail.ts.net" {
		t.Fatalf("a Funnel failure dropped the saved public_url: %q", d.Store().PublicURL())
	}
	// The saved address comes back as ready when Tailscale is not installed.
	t.Setenv(tailscale.BinEnv, "")
	off := ensureLink(t, d)
	if off.Mode != "ready" || off.URL != "https://saved.tail.ts.net" || off.Reason != "" {
		t.Fatalf("reply without Tailscale and a saved url = %+v, want the saved url and mode ready", off)
	}
	// Put the fake back and let Funnel work again: the live address refreshes it.
	_, _ = fakeTailscale(t, "mac.tail9999.ts.net")

	// Funnel working again refreshes the saved address.
	t.Setenv("FAKE_TS_FUNNEL_FAIL", "")
	fresh := ensureLink(t, d)
	if fresh.URL != "https://mac.tail9999.ts.net" || fresh.Mode != "ready" || fresh.Reason != "" {
		t.Fatalf("reply after recovery = %+v, want the live https url, mode ready and no reason", fresh)
	}
}

func TestUnlinkOverSocketClearsPairingAndClosesPhone(t *testing.T) {
	_, _ = fakeTailscale(t, "mac.tail9999.ts.net")
	d := startDaemon(t)

	// Pair through ensure-link + /api/pair.
	link := ensureLink(t, d)
	body, _ := json.Marshal(map[string]string{"code": link.Code})
	resp, err := postJSON(fmt.Sprintf("http://127.0.0.1:%d/api/pair", d.Port()), string(body))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	var token string
	for _, c := range resp.Cookies() {
		if c.Name == "nod_token" {
			token = c.Value
		}
	}
	resp.Body.Close()
	if token == "" {
		t.Fatalf("pair set no nod_token cookie")
	}
	if !d.Store().Paired() {
		t.Fatalf("daemon not paired after /api/pair")
	}

	// The bridge connects, attaches with hello, and asks to unlink.
	conn, w := dialDaemon(t, d)
	defer conn.Close()
	reader := bufio.NewScanner(conn)
	lines := make(chan map[string]any, 16)
	go func() {
		for reader.Scan() {
			var m map[string]any
			if json.Unmarshal(reader.Bytes(), &m) == nil {
				lines <- m
			}
		}
		close(lines)
	}()
	write := func(line string) {
		if err := w.write(line); err != nil {
			t.Fatalf("write %s: %v", line, err)
		}
	}
	write(`{"type":"hello","project":"demo"}`)
	write(`{"type":"unlink"}`)

	// The bridge is told unlinked.
	sawUnlinked := false
	deadline := time.After(5 * time.Second)
	for !sawUnlinked {
		select {
		case m, ok := <-lines:
			if !ok {
				t.Fatalf("socket closed before unlinked arrived")
			}
			if m["type"] == "unlinked" {
				sawUnlinked = true
			}
		case <-deadline:
			t.Fatalf("no unlinked line after socket unlink")
		}
	}

	// state.json no longer holds a token hash; the phone's cookie now 401s.
	if d.Store().Paired() {
		t.Fatalf("unlink left pairing in the store")
	}
	raw, err := os.ReadFile(d.Store().StatePath())
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	var st struct {
		TokenHash string `json:"tokenHash"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("state.json: %v", err)
	}
	if st.TokenHash != "" {
		t.Fatalf("state.json still holds tokenHash %q", st.TokenHash)
	}
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/session", d.Port()), nil)
	req.AddCookie(&http.Cookie{Name: "nod_token", Value: token})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/session after unlink: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("GET /api/session after unlink = %d, want 401", resp.StatusCode)
	}

	// A fresh ensure-link after unlink is unpaired again and issues a new code.
	after := ensureLink(t, d)
	if after.Paired {
		t.Fatalf("ensure-link after unlink says paired=true")
	}
	if len(after.Code) != 6 || after.Code == link.Code {
		t.Fatalf("ensure-link after unlink code = %q, want a fresh 6-digit code (old %q)", after.Code, link.Code)
	}
}

// TestLinkAddressTailscaleFailureKeepsGoing checks that a Tailscale binary
// that hangs or fails does not hold the socket long: the reply still comes
// back with a code within the Funnel timeout budget.
func TestEnsureLinkSurvivesFailingTailscaleQuickly(t *testing.T) {
	// The fake fails funnel at once with the CLI's own stderr.
	_, _ = fakeTailscale(t, "mac.tail9999.ts.net")
	t.Setenv("FAKE_TS_STATUS_JSON", `{}`)
	t.Setenv("FAKE_TS_FUNNEL_FAIL", "not logged in")
	d := startDaemon(t)
	start := time.Now()
	link := ensureLink(t, d)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("ensure-link took %v after a fast failure, want well under the Funnel timeout", elapsed)
	}
	if link.Mode != "funnel_failed" || !strings.Contains(link.Reason, "not logged in") || len(link.Code) != 6 {
		t.Fatalf("reply = %+v, want mode funnel_failed with the CLI's reason and a 6-digit code", link)
	}
}

// --- tiny HTTP helpers ------------------------------------------------------

func postJSON(url, body string) (*http.Response, error) {
	return http.Post(url, "application/json", strings.NewReader(body))
}

// The address is closed when it is the phone link's, and left alone when the
// owner serves something else there.
func TestDisableFunnelClosesOnlyItsOwn(t *testing.T) {
	for proxy, closes := range map[string]bool{"http://127.0.0.1:8790": true, "http://127.0.0.1:3000": false} {
		dir, _ := fakeTailscale(t, "fake.tailnet.ts.net")
		t.Setenv("FAKE_TS_FUNNEL_JSON", `{"Web":{"fake.tailnet.ts.net:443":{"Handlers":{"/":{"Proxy":"`+proxy+`"}}}}}`)
		if err := tailscale.DisableFunnel(8790); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(calls(t, dir), "\n"), "funnel --https=443 off"); got != closes {
			t.Errorf("%s: closed %v", proxy, got)
		}
	}
}
