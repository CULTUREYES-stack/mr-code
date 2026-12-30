package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/scripts"
	tea "github.com/charmbracelet/bubbletea"
)

// updateOS is the system the update path follows; tests set it to walk
// another system's path.
var updateOS = runtime.GOOS

const installGuide = "https://github.com/CULTUREYES-stack/mr-code#install-or-update"

type updateMsg struct {
	tag       string
	requested bool
	once      bool // asked for beside the window's own clock
	err       error
}
type updateInstalledMsg struct {
	err    error
	output string
}

// updateEvery: a window that stays open checks again this often, so it learns
// of a new release without a restart.
const updateEvery = 3 * time.Hour

// updateNews says there is a newer version and how to get it, or "".
func (m *model) updateNews() string {
	switch {
	case m.updateInstalled && m.updateReady != "":
		return "Mr. Code " + strings.TrimPrefix(m.updateReady, "v") + " is ready · /restart opens it on this chat"
	case m.updateVersion != "":
		return "New version " + strings.TrimPrefix(m.updateVersion, "v") + " is out · /update installs it while you work"
	}
	return ""
}

// tellUpdate says it once for each version and each session: in the chat, or on
// the start screen of an empty one. A turn is never written into; it waits for
// the end.
func (m *model) tellUpdate() {
	news := m.updateNews()
	if news == "" || m.updateTold == news || m.busy || m.working {
		return
	}
	m.updateTold = news
	if len(m.blocks) == 0 {
		m.refreshTranscript()
		return
	}
	m.addBlock("notice", "Update", news)
}

func updateLater() tea.Cmd {
	return tea.Tick(updateEvery, func(time.Time) tea.Msg { return checkUpdate(false) })
}

func checkUpdate(requested bool) updateMsg {
	result := updateMsg{requested: requested}
	currentParsed := false
	var current, latest [3]int
	if n, _ := fmt.Sscanf(version, "%d.%d.%d", &current[0], &current[1], &current[2]); n == 3 && version == fmt.Sprintf("%d.%d.%d", current[0], current[1], current[2]) {
		currentParsed = true
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil && !requested {
		return result
	}
	cache := filepath.Join(cacheDir, "mrcode", "latest")
	var tag string
	if info, err := os.Stat(cache); !requested && cacheDir != "" && err == nil && info.Size() < 100 && time.Since(info.ModTime()) < 15*time.Minute {
		data, _ := os.ReadFile(cache)
		tag = string(data)
	} else {
		client := http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get("https://api.github.com/repos/CULTUREYES-stack/mr-code/releases/latest")
		if err != nil {
			result.err = fmt.Errorf("could not check GitHub: %w", err)
			return result
		}
		defer resp.Body.Close()
		var release struct {
			Tag string `json:"tag_name"`
		}
		if resp.StatusCode != http.StatusOK {
			result.err = fmt.Errorf("GitHub returned HTTP %d. Try /update again later.", resp.StatusCode)
			return result
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
			result.err = errors.New("GitHub returned an invalid release response.")
			return result
		}
		tag = release.Tag
		if cacheDir != "" && len(tag) < 100 && os.MkdirAll(filepath.Dir(cache), 0700) == nil {
			_ = os.WriteFile(cache, []byte(tag), 0600)
		}
	}
	if n, _ := fmt.Sscanf(tag, "v%d.%d.%d", &latest[0], &latest[1], &latest[2]); n != 3 ||
		tag != fmt.Sprintf("v%d.%d.%d", latest[0], latest[1], latest[2]) {
		result.err = errors.New("GitHub did not report a stable release version.")
		return result
	}
	if !currentParsed {
		result.tag = tag
		return result
	}
	for i, part := range latest {
		if part > current[i] {
			result.tag = tag
			return result
		}
		if part < current[i] {
			break
		}
	}
	return result
}

// installLimit ends an install that hangs: its two downloads end by
// themselves in half that time.
const installLimit = 10 * time.Minute

// installUpdate installs the newest release, the one /update offered,
// whatever version this terminal's settings name.
func installUpdate() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}
	if manager := packageManager(executable); manager != "" {
		return "", errors.New("Mr. Code was installed with " + manager + "; quit and run that to update, so it keeps track of the new version")
	}
	if updateOS == "windows" {
		return installOnWindows(executable)
	}
	if filepath.Base(executable) != "mrcode" {
		return "", errors.New("expected an executable named mrcode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), installLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", scripts.Install)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "MRCODE_INSTALL_DIR="+filepath.Dir(executable), "MRCODE_UPDATE=1", "MRCODE_VERSION=", "MRCODE_REPOSITORY=")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		return output.String(), fmt.Errorf("update failed: %w", err)
	}
	if dir, err := os.UserCacheDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, "mrcode", "latest"))
	}
	return output.String(), nil
}

// packageManager names the command that updates an install made by Homebrew or
// npm, or "" for an install Mr. Code manages itself.
func packageManager(executable string) string {
	path := filepath.ToSlash(executable)
	switch {
	case strings.Contains(path, "/Cellar/mrcode/"):
		return "Homebrew (brew upgrade mrcode)"
	case strings.Contains(path, "/node_modules/mrcode/"):
		return "npm (npm install -g mrcode@latest)"
	}
	return ""
}

// installOnWindows puts the new version in place while this one runs. Windows
// cannot overwrite a running program but lets it be renamed: it moves aside to
// mrcode.exe.old, the installer writes mrcode.exe, and a failed install moves
// it back. The old file goes at the next start.
func installOnWindows(executable string) (string, error) {
	if !strings.EqualFold(filepath.Base(executable), "mrcode.exe") {
		return "", errors.New("expected an executable named mrcode.exe")
	}
	script, err := os.CreateTemp("", "mrcode-install-*.ps1")
	if err != nil {
		return "", err
	}
	defer os.Remove(script.Name())
	if _, err := script.WriteString(scripts.InstallWindows); err != nil {
		script.Close()
		return "", err
	}
	script.Close()
	aside := executable + ".old"
	_ = os.Remove(aside)
	if err := os.Rename(executable, aside); err != nil {
		return "", fmt.Errorf("update failed: %w; the PowerShell steps are at %s", err, installGuide)
	}
	ctx, cancel := context.WithTimeout(context.Background(), installLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script.Name())
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(), "MRCODE_INSTALL_DIR="+filepath.Dir(executable), "MRCODE_VERSION=", "MRCODE_REPOSITORY=")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		_ = os.Remove(executable) // a part of the new one, if any
		_ = os.Rename(aside, executable)
		return output.String(), fmt.Errorf("update failed: %w; the PowerShell steps are at %s", err, installGuide)
	}
	if dir, err := os.UserCacheDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, "mrcode", "latest"))
	}
	return output.String(), nil
}

// restartArgs open the same project on the same chat, or a new one when it
// had nothing saved, with the launch flags this run had. The permission level
// is the one saved with the project.
func restartArgs(again restartRequest, launched []string) []string {
	args := []string{"-C", again.root}
	if again.chat != "" {
		args = append(args, "--chat="+again.chat)
	}
	return append(args, launchFlags(launched)...)
}

// reopen runs the installed program on the same project and chat with the
// same launch flags, and returns its exit code. A child process
// is the one way that works the same on every system.
func reopen(again restartRequest) int {
	cmd := exec.Command(startedAs, restartArgs(again, os.Args[1:])...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if again.remote {
		cmd.Env = append(os.Environ(), phoneOnEnv+"=1")
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "mrcode:", err)
		return 1
	}
	return 0
}

// handleRestart closes this screen and opens the installed version on the
// same chat.
func (m *model) handleRestart() (*model, tea.Cmd) {
	if m.inEditor() {
		m.addBlock("notice", "Restart", "Close this chat in your editor and open it again.")
		return m, nil
	}
	if m.busy {
		m.addBlock("notice", "Restart", "Finish or stop the current turn first.")
		return m, nil
	}
	running, which := 0, ""
	if m.project != nil {
		for _, v := range m.project.Shells() {
			if v.Running {
				running++
				which += fmt.Sprint(v.ID, " ")
			}
		}
	}
	if running > 0 && m.restartWarned != which {
		m.restartWarned = which
		m.addBlock("notice", "Restart", fmt.Sprintf("%d %s still running; closing Mr. Code stops it. /restart again to restart now.", running, plural(running, "shell")))
		return m, nil
	}
	m.restart = true
	return m, tea.Quit
}
