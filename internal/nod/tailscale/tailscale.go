// Package tailscale wires the internet link for Nod: it finds the Tailscale
// CLI and turns on Tailscale Funnel for the daemon's loopback port, so the
// phone can reach the daemon at https://<machine>.<tailnet>.ts.net with TLS
// ending on this computer.
//
// Tailscale is optional. When it is not installed, Detect reports false and
// Setup returns ErrMissing; the caller shows InstallHint and keeps working
// on the local loopback address.
package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// FunnelTimeout bounds one `tailscale funnel --bg <port>` run.
	FunnelTimeout = 8 * time.Second
	// StatusTimeout bounds one `tailscale status --json` run.
	StatusTimeout = 4 * time.Second
	// waitDelay is how long a stopped command may keep its output pipes open
	// (a shell script's child such as sleep) before Go closes them.
	waitDelay = 1 * time.Second

	// BinEnv pins the Tailscale CLI when set: a path to the binary, or empty
	// for "not installed". Tests point it at a fake script; an owner whose
	// CLI lives somewhere unusual can set it too. When unset, Detect looks
	// in PATH and, on macOS, in the Tailscale app.
	BinEnv = "NOD_TAILSCALE_BIN"

	// InstallHint is the one plain line shown when Tailscale is not
	// installed.
	InstallHint = "To reach it from the internet, install Tailscale (free) — nod will walk you through it: run /remote-control again after."

	// AppPath is where the macOS Tailscale app keeps its CLI.
	AppPath = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
)

// ErrMissing means the Tailscale CLI was not found on this computer.
var ErrMissing = errors.New("tailscale is not installed")

// Detect finds the Tailscale CLI: the path pinned by NOD_TAILSCALE_BIN when
// that variable is set, else `tailscale` in PATH, else on macOS the CLI
// inside the Tailscale app (in /Applications or ~/Applications), else on
// Windows the usual install folders (Program Files and Program Files (x86)).
func Detect() (string, bool) {
	if pinned, ok := os.LookupEnv(BinEnv); ok {
		if pinned != "" && isExecutable(pinned) {
			return pinned, true
		}
		return "", false
	}
	if path, err := exec.LookPath("tailscale"); err == nil {
		return path, true
	}
	if runtime.GOOS == "darwin" {
		candidates := []string{AppPath}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, "Applications", "Tailscale.app", "Contents", "MacOS", "Tailscale"))
		}
		for _, path := range candidates {
			if isExecutable(path) {
				return path, true
			}
		}
	}
	for _, path := range windowsPaths() {
		if isExecutable(path) {
			return path, true
		}
	}
	return "", false
}

// windowsPaths are the usual Tailscale install folders on Windows. It is
// empty on every other system, so the walk is free there.
func windowsPaths() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	programFiles := os.Getenv("ProgramFiles")
	if programFiles == "" {
		programFiles = `C:\Program Files`
	}
	programFilesX86 := os.Getenv("ProgramFiles(x86)")
	if programFilesX86 == "" {
		programFilesX86 = `C:\Program Files (x86)`
	}
	return []string{
		filepath.Join(programFiles, "Tailscale", "tailscale.exe"),
		filepath.Join(programFilesX86, "Tailscale", "tailscale.exe"),
	}
}

// isExecutable reports whether path is a file the system will run. macOS and
// Linux mark that with the execute bit; Windows has no mode bits (every
// regular file reports 0666) and runs .exe files, so there a regular file
// whose name ends in .exe (case-insensitively) counts.
func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	return fi.Mode()&0o111 != 0
}

// EnableFunnel turns Tailscale Funnel on for the loopback port and returns
// the public https address (https://<machine>.<tailnet>.ts.net). Running it
// again when Funnel is already on succeeds. It uses its own time budget
// (FunnelTimeout + StatusTimeout).
func EnableFunnel(port int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), FunnelTimeout+StatusTimeout)
	defer cancel()
	return EnableFunnelCtx(ctx, port)
}

// EnableFunnelCtx is EnableFunnel under the caller's deadline. It runs
// `tailscale funnel --bg <port>`, then reads the machine's DNS name from
// `tailscale status --json` (Self.DNSName, trailing dot stripped).
func EnableFunnelCtx(ctx context.Context, port int) (string, error) {
	bin, ok := Detect()
	if !ok {
		return "", ErrMissing
	}
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("invalid port %d", port)
	}
	fctx, cancel := context.WithTimeout(ctx, FunnelTimeout)
	_, err := run(fctx, bin, "funnel", "--bg", strconv.Itoa(port))
	cancel()
	if err != nil {
		return "", fmt.Errorf("tailscale funnel --bg %d: %w", port, err)
	}
	sctx, cancel := context.WithTimeout(ctx, StatusTimeout)
	out, err := run(sctx, bin, "status", "--json")
	cancel()
	if err != nil {
		return "", fmt.Errorf("tailscale status: %w", err)
	}
	host, err := parseDNSName(out)
	if err != nil {
		return "", err
	}
	return "https://" + host, nil
}

// DisableFunnel closes the public address EnableFunnel opened for port. It
// leaves alone what the owner serves there by themselves.
func DisableFunnel(port int) error {
	bin, ok := Detect()
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), FunnelTimeout+StatusTimeout)
	defer cancel()
	out, err := run(ctx, bin, "funnel", "status", "--json")
	if err != nil {
		return fmt.Errorf("tailscale funnel status: %w", err)
	}
	var on struct {
		Web map[string]struct {
			Handlers map[string]struct{ Proxy string }
		}
	}
	if err := json.Unmarshal([]byte(out), &on); err != nil {
		return fmt.Errorf("tailscale funnel status: %w", err)
	}
	for address, web := range on.Web {
		if strings.HasSuffix(address, ":443") && len(web.Handlers) == 1 && web.Handlers["/"].Proxy == LocalURL(port) {
			if _, err := run(ctx, bin, "funnel", "--https=443", "off"); err != nil {
				return fmt.Errorf("tailscale funnel off: %w", err)
			}
		}
	}
	return nil
}

// Setup finds Tailscale and turns Funnel on for port. It returns the public
// https address, or ErrMissing when Tailscale is not installed.
func Setup(ctx context.Context, port int) (string, error) {
	if _, ok := Detect(); !ok {
		return "", ErrMissing
	}
	return EnableFunnelCtx(ctx, port)
}

// LocalURL is the loopback address the daemon listens on for a port.
func LocalURL(port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

// parseDNSName reads Self.DNSName out of `tailscale status --json` and
// returns it without the trailing dot.
func parseDNSName(out string) (string, error) {
	var st struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		return "", fmt.Errorf("could not read tailscale status: %v", err)
	}
	host := strings.TrimSuffix(strings.TrimSpace(st.Self.DNSName), ".")
	if host == "" {
		return "", errors.New("tailscale status has no DNS name (is Tailscale installed, running and logged in?)")
	}
	return host, nil
}

// run executes the CLI and returns stdout. Errors carry a short, plain
// reason: what was run, and the first of its stderr or stdout.
func run(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return stdout.String(), fmt.Errorf("took too long (%v)", ctxErr)
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = strings.TrimSpace(stdout.String())
	}
	if msg == "" {
		return stdout.String(), err
	}
	return stdout.String(), fmt.Errorf("%v: %s", err, OneLine(msg))
}

// OneLine collapses whitespace and caps a command's message so it reads
// plainly in the terminal, the link card and the logs.
func OneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const limit = 240
	if len(s) > limit {
		cut := limit
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}
