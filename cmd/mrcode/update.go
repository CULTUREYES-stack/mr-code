package main

import (
	"bytes"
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
)

// updateOS is the system the update path follows; tests set it to walk
// another system's path.
var updateOS = runtime.GOOS

const installGuide = "https://github.com/CULTUREYES-stack/mr-code#install-or-update"

type updateMsg struct {
	tag       string
	requested bool
	err       error
}
type updateInstalledMsg struct {
	err    error
	output string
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

func installUpdate() (string, error) {
	if updateOS == "windows" {
		return "", errors.New("close Mr. Code and follow the Windows PowerShell update instructions at " + installGuide)
	}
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
	if filepath.Base(executable) != "mrcode" {
		return "", errors.New("expected an executable named mrcode")
	}
	cmd := exec.Command("sh", "-c", scripts.Install)
	cmd.Env = append(os.Environ(), "MRCODE_INSTALL_DIR="+filepath.Dir(executable), "MRCODE_UPDATE=1")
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
