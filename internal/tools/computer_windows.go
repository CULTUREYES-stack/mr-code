//go:build windows

package tools

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"unicode/utf16"
)

//go:embed computer_windows.ps1
var windowsScreen string

// win runs one step of the screen script in the PowerShell every Windows has.
func win(ctx context.Context, ask map[string]any, into any) error {
	ask["pid"] = os.Getpid()
	raw, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	units := utf16.Encode([]rune("$ProgressPreference='SilentlyContinue'; & ([scriptblock]::Create([Console]::In.ReadToEnd()))"))
	encoded := make([]byte, 2*len(units))
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[2*i:], unit)
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Sta", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	// The step travels inside the script as base64, so no letter is read as code.
	cmd.Stdin = strings.NewReader("$given = '" + base64.StdEncoding.EncodeToString(raw) + "'\n" + windowsScreen)
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if errors.As(err, &failed) && len(failed.Stderr) > 0 {
			return errors.New(strings.TrimSpace(string(failed.Stderr)))
		}
		return err
	}
	answer, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, into)
}

func screenReady(ctx context.Context, _ bool) (areas []screenArea, missing string, err error) {
	var now struct{ Areas []screenArea }
	if err := win(ctx, map[string]any{"do": "ready"}, &now); err != nil {
		return nil, "", err
	}
	if len(now.Areas) == 0 {
		return nil, "There is no screen here: Mr. Code runs without a desktop.", nil
	}
	return now.Areas, "", nil
}

// screenWords reads the app in front the way a screen reader does.
func screenWords(ctx context.Context, may func(string, bool) error) (string, []screenWord, error) {
	program, err := winReach(ctx, screenStep{}, may)
	if err != nil {
		return "", nil, err
	}
	var said struct{ Words []screenWord }
	err = win(ctx, map[string]any{"do": "words", "most": mostWords}, &said)
	return program, said.Words, err
}

func windowApps(ctx context.Context) []string {
	var open struct{ Apps []string }
	_ = win(ctx, map[string]any{"do": "windows"}, &open)
	return open.Apps
}

// winReach asks where a step would land, and whether it may.
func winReach(ctx context.Context, step screenStep, may func(string, bool) error) (string, error) {
	var at struct {
		Programs []string
		Host     bool
	}
	if err := win(ctx, map[string]any{"do": "where", "step": step}, &at); err != nil {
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
	ask := map[string]any{"do": step.Do, "step": step}
	if step.Do == "press" {
		held, key, err := keyCombo(step.Text)
		if err != nil {
			return err
		}
		codes := []int{}
		for _, name := range held {
			codes = append(codes, map[string]int{"cmd": 0x5B, "ctrl": 0x11, "alt": 0x12, "shift": 0x10}[name])
		}
		ask["keys"] = append(codes, pressable[key].windows)
	}
	if step.Do != "open" {
		if _, err := winReach(ctx, step, may); err != nil {
			return err
		}
	}
	return win(ctx, ask, &struct{}{})
}

func screenPicture(ctx context.Context, file string, area screenArea) (string, error) {
	var open struct{ Windows []string }
	if err := win(ctx, map[string]any{"do": "picture", "file": file, "area": area}, &open); err != nil {
		return "", err
	}
	return strings.Join(open.Windows, "\n"), nil
}
