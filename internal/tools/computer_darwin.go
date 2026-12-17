//go:build darwin

package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

//go:embed computer_darwin.js
var macScreen string

// mac runs one step of the screen script. It belongs to the terminal app, so
// macOS asks the owner about that app.
func mac(ctx context.Context, ask map[string]any, into any) error {
	ask["above"] = programsAbove(ctx)
	raw, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", macScreen, string(raw))
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			return errors.New(strings.TrimSpace(string(failed.Stderr)))
		}
		return err
	}
	return json.Unmarshal(out, into)
}

// programsAbove are the programs Mr. Code runs under: its terminal is one.
func programsAbove(ctx context.Context) []int {
	var above []int
	for pid := os.Getpid(); pid > 1 && len(above) < 32; {
		above = append(above, pid)
		out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			break
		}
		if pid, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
			break
		}
	}
	return above
}

func screenReady(ctx context.Context, acts bool) (areas []screenArea, missing string, err error) {
	var now struct {
		Areas    []screenArea
		See, Act bool
	}
	if err := mac(ctx, map[string]any{"do": "ready", "acts": acts}, &now); err != nil {
		return nil, "", err
	}
	if len(now.Areas) == 0 {
		return nil, "There is no screen here: Mr. Code runs without a desktop.", nil
	}
	var need []string
	if !now.See {
		need = append(need, "Screen Recording")
	}
	if acts && !now.Act {
		need = append(need, "Accessibility")
	}
	if len(need) > 0 {
		return nil, "Nothing was seen or done: macOS lets a program see the screen or use the mouse only after the owner switches it on, once, for the app Mr. Code runs in (their terminal). macOS has just asked them. Tell them: System Settings, Privacy & Security, " + strings.Join(need, " and ") + ", switch on their terminal app, then close and open it again.", nil
	}
	return now.Areas, "", nil
}

// screenWords reads the app in front the way a screen reader does.
func screenWords(ctx context.Context, may func(string, bool) error) (string, []screenWord, error) {
	program, err := macReach(ctx, screenStep{}, may)
	if err != nil {
		return "", nil, err
	}
	var said struct {
		Trusted bool
		Words   []screenWord
	}
	if err := mac(ctx, map[string]any{"do": "words", "most": mostWords}, &said); err != nil {
		return "", nil, err
	}
	if !said.Trusted {
		return "", nil, errors.New("macOS gives its words only after the owner switches on their terminal app in System Settings, Privacy & Security, Accessibility")
	}
	return program, said.Words, nil
}

func windowApps(ctx context.Context) []string {
	var open struct{ Apps []string }
	_ = mac(ctx, map[string]any{"do": "windows"}, &open)
	return open.Apps
}

// macReach asks where a step would land, and whether it may.
func macReach(ctx context.Context, step screenStep, may func(string, bool) error) (string, error) {
	var at struct {
		Programs []string
		Host     bool
	}
	if err := mac(ctx, map[string]any{"do": "where", "step": step}, &at); err != nil {
		return "", err
	}
	program := ""
	for _, program = range at.Programs {
		if err := may(program, at.Host); err != nil {
			return "", err
		}
	}
	if program == "" {
		return "", may("", at.Host)
	}
	return program, nil
}

func screenDo(ctx context.Context, step screenStep, may func(string, bool) error) error {
	if step.Do == "open" {
		if out, err := exec.CommandContext(ctx, "/usr/bin/open", "-a", step.Text).CombinedOutput(); err != nil {
			return errors.New(strings.TrimSpace(string(out)))
		}
		return nil
	}
	ask := map[string]any{"do": step.Do, "step": step}
	if step.Do == "press" {
		held, key, err := keyCombo(step.Text)
		if err != nil {
			return err
		}
		ask["held"], ask["key"] = held, pressable[key].mac
	}
	// The script asks first where the step would land, and only then acts.
	if _, err := macReach(ctx, step, may); err != nil {
		return err
	}
	return mac(ctx, ask, &struct{}{})
}

func screenPicture(ctx context.Context, file string, area screenArea) (string, error) {
	if out, err := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", fmt.Sprintf("-R%.0f,%.0f,%.0f,%.0f", area.X, area.Y, area.Width, area.Height), "-t", "png", file).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
	}
	var open struct{ Windows []string }
	if err := mac(ctx, map[string]any{"do": "windows"}, &open); err != nil {
		return "", err
	}
	return strings.Join(open.Windows, "\n"), nil
}
