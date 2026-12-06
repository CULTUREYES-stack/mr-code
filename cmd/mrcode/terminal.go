package main

import (
	"encoding/base64"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func osc52Copy(text string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	os.Stdout.WriteString("\x1b]52;c;" + encoded + "\x1b\\")
}

func setupSignals() {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		if sig == syscall.SIGHUP || sig == syscall.SIGTERM {
			restoreTerminal()
			os.Exit(0)
		}
	}()
}

func restoreTerminal() {
	os.Stdout.WriteString("\x1b[?1049l")
	os.Stdout.WriteString("\x1b[?25h")
	os.Stdout.WriteString("\x1b[?1000l")
	os.Stdout.WriteString("\x1b[?1002l")
	os.Stdout.WriteString("\x1b[?1006l")
}

func detectSSH() bool {
	return os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != ""
}

func detectTmux() bool {
	return os.Getenv("TMUX") != ""
}

func termSupportsImages() bool {
	term := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	if strings.Contains(term, "iterm") || strings.Contains(term, "kitty") || strings.Contains(term, "wezterm") || strings.Contains(term, "ghostty") {
		return true
	}
	term = strings.ToLower(os.Getenv("TERM"))
	return strings.Contains(term, "kitty") || strings.Contains(term, "ghostty")
}
