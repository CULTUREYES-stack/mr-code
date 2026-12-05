package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/CULTUREYES-stack/mr-code/scripts"
	tea "github.com/charmbracelet/bubbletea"
)

type updateMsg string

func checkUpdate() tea.Msg {
	var current, latest [3]int
	if n, _ := fmt.Sscanf(version, "%d.%d.%d", &current[0], &current[1], &current[2]); n != 3 ||
		version != fmt.Sprintf("%d.%d.%d", current[0], current[1], current[2]) {
		return updateMsg("")
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return updateMsg("")
	}
	cache := filepath.Join(cacheDir, "mrcode", "latest")
	var tag string
	if info, err := os.Stat(cache); err == nil && info.Size() < 100 && time.Since(info.ModTime()) < 10*time.Minute {
		data, _ := os.ReadFile(cache)
		tag = string(data)
	} else {
		client := http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get("https://api.github.com/repos/CULTUREYES-stack/mr-code/releases/latest")
		if err != nil {
			return updateMsg("")
		}
		defer resp.Body.Close()
		var release struct {
			Tag string `json:"tag_name"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release) != nil {
			return updateMsg("")
		}
		tag = release.Tag
		if len(tag) < 100 && os.MkdirAll(filepath.Dir(cache), 0700) == nil {
			_ = os.WriteFile(cache, []byte(tag), 0600)
		}
	}
	if n, _ := fmt.Sscanf(tag, "v%d.%d.%d", &latest[0], &latest[1], &latest[2]); n != 3 ||
		tag != fmt.Sprintf("v%d.%d.%d", latest[0], latest[1], latest[2]) {
		return updateMsg("")
	}
	for i, part := range latest {
		if part > current[i] {
			return updateMsg(tag)
		}
		if part < current[i] {
			break
		}
	}
	return updateMsg("")
}

func installUpdate() error {
	if runtime.GOOS == "windows" {
		return errors.New("close Mr. Code and follow the Windows PowerShell update instructions at https://github.com/CULTUREYES-stack/mr-code#install-or-update")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	if filepath.Base(executable) != "mrcode" {
		return errors.New("expected an executable named mrcode")
	}
	cmd := exec.Command("sh", "-c", scripts.Install)
	cmd.Env = append(os.Environ(), "MRCODE_INSTALL_DIR="+filepath.Dir(executable), "MRCODE_UPDATE=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	if dir, err := os.UserCacheDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, "mrcode", "latest"))
	}
	return nil
}
