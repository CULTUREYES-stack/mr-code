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
		info, err := os.Stat(m.root)
		if err == nil && info.IsDir() {
			checks = append(checks, fmt.Sprintf("Workspace: %s (writable: %v)", m.root, isWritable(m.root)))
		}
	}
	if m.client != nil {
		checks = append(checks, fmt.Sprintf("Provider: %s · model %s", m.baseURL, m.modelName))
	} else {
		checks = append(checks, "Provider: not connected")
	}
	term := os.Getenv("TERM_PROGRAM")
	checks = append(checks, fmt.Sprintf("Terminal: %s", term))
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("sandbox-exec"); err == nil {
			checks = append(checks, "Sandbox: sandbox-exec available (MRCODE_SANDBOX=1 to enable)")
		}
	} else if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err == nil {
			checks = append(checks, "Sandbox: bubblewrap available")
		} else {
			checks = append(checks, "Sandbox: bubblewrap not installed (commands run unsandboxed)")
		}
	}
	if git, err := exec.LookPath("git"); err == nil {
		checks = append(checks, "Git: "+git)
	} else {
		checks = append(checks, "Git: not found")
	}
	if _, err := exec.LookPath("gopls"); err == nil {
		checks = append(checks, "Go LSP: gopls found")
	} else {
		checks = append(checks, "Go LSP: not installed")
	}
	if _, err := exec.LookPath("pyright"); err == nil {
		checks = append(checks, "Python LSP: pyright found")
	}
	if _, err := exec.LookPath("tsserver"); err == nil {
		checks = append(checks, "TypeScript LSP: tsserver found")
	}
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err == nil {
			checks = append(checks, "Sandbox: bubblewrap available")
		} else {
			checks = append(checks, "Sandbox: bubblewrap not installed")
		}
	} else if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("sandbox-exec"); err == nil {
			checks = append(checks, "Sandbox: sandbox-exec available (opt-in with MRCODE_SANDBOX=1)")
		} else {
			checks = append(checks, "Sandbox: sandbox-exec not found")
		}
	}
	if m.modelName != "" {
		checks = append(checks, fmt.Sprintf("Provider configured: %s · model %s · %s", m.baseURL, m.modelName, m.apiStatus))
	} else {
		checks = append(checks, "Provider: not connected")
	}
	checks = append(checks, fmt.Sprintf("Mr. Code %s on %s/%s", version, runtime.GOOS, runtime.GOARCH))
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
