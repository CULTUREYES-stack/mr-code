package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func (m *model) doctorReport() string {
	var checks []string
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	checks = append(checks, fmt.Sprintf("Home: %s", home))
	checks = append(checks, fmt.Sprintf("Config: %s", filepath.Join(configDir, "mrcode")))
	if m.root != "" {
		if info, err := os.Stat(m.root); err == nil && info.IsDir() {
			checks = append(checks, fmt.Sprintf("Workspace: %s (writable: %v)", m.root, isWritable(m.root)))
		}
	}
	if m.client != nil && m.modelName != "" {
		checks = append(checks, fmt.Sprintf("Provider: %s · model %s · %s", m.baseURL, m.modelName, m.apiStatus))
	} else {
		checks = append(checks, "Provider: not connected (use /connect)")
	}
	if term := os.Getenv("TERM_PROGRAM"); term != "" {
		checks = append(checks, "Terminal: "+term)
	}
	// The sandbox is on by default, so doctor states which one is actually
	// protecting commands rather than telling the owner to switch it on.
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err == nil {
			checks = append(checks, "Sandbox: on by default — writes limited to the project and temp folders, network closed")
		} else {
			checks = append(checks, "Sandbox: none — sandbox-exec not found; commands run with your full account")
		}
	case "linux":
		if _, err := exec.LookPath("bwrap"); err == nil {
			checks = append(checks, "Sandbox: on by default — project writable, rest read-only, network closed")
		} else {
			checks = append(checks, "Sandbox: none — install bubblewrap (bwrap) to isolate commands")
		}
	case "windows":
		checks = append(checks, "Sandbox: none on Windows yet — use --sandbox-image=IMAGE for a container")
	}
	if git, err := exec.LookPath("git"); err == nil {
		checks = append(checks, "Git: "+git)
	} else {
		checks = append(checks, "Git: not found")
	}
	var langs, missing []string
	for _, srv := range []struct{ name, label string }{
		{"gopls", "Go"}, {"pyright-langserver", "Python"}, {"typescript-language-server", "TypeScript/JS"}, {"rust-analyzer", "Rust"},
	} {
		if _, err := exec.LookPath(srv.name); err == nil {
			langs = append(langs, srv.label)
		} else {
			missing = append(missing, srv.name)
		}
	}
	checks = append(checks, "Code navigation: "+strings.Join(langs, ", "))
	if len(missing) > 0 {
		checks = append(checks, "Missing language servers: "+strings.Join(missing, ", "))
	}
	checks = append(checks, fmt.Sprintf("Mr. Code %s on %s/%s", version, runtime.GOOS, runtime.GOARCH))
	checks = append(checks, "\nInstructions\n"+m.instructionReport())
	if entries, err := os.ReadDir(m.stateDir); err == nil {
		count, bytes := 0, int64(0)
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "session-") && filepath.Ext(entry.Name()) == ".json" {
				if info, err := entry.Info(); err == nil {
					count++
					bytes += info.Size()
				}
			}
		}
		checks = append(checks, fmt.Sprintf("Saved chats: %d · %.1f MiB · review with /sessions", count, float64(bytes)/(1<<20)))
	}
	return strings.Join(checks, "\n")
}

func isWritable(path string) bool {
	f, err := os.OpenFile(filepath.Join(path, ".mrcode-test"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(filepath.Join(path, ".mrcode-test"))
	return true
}

func uninstall(dryRun, purge bool) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	target, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	configDir, err := os.UserConfigDir()
	if err != nil && purge {
		return err
	}
	dataDir := filepath.Join(configDir, "mrcode")
	if dryRun {
		fmt.Printf("Would remove %s\n", target)
		if purge {
			fmt.Printf("Would remove settings and sessions at %s\n", dataDir)
		} else {
			fmt.Println("Settings and sessions would be kept.")
		}
		return nil
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	if purge {
		if err := os.RemoveAll(dataDir); err != nil {
			return fmt.Errorf("binary removed, settings and sessions could not be removed: %w", err)
		}
	}
	fmt.Printf("Uninstalled %s\n", target)
	return nil
}
