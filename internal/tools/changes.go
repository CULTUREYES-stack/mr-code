package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

const maxEditBytes = 2 << 20

type fileVersion struct {
	Exists   bool
	Mode     os.FileMode
	Contents []byte
}

type fileChange struct {
	Path          string
	Before, After fileVersion
}

func previewChange(ctx context.Context, before, after fileVersion) string {
	dir, err := os.MkdirTemp("", "mrcode-preview-*")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	for name, version := range map[string]fileVersion{"before": before, "after": after} {
		if err := os.WriteFile(filepath.Join(dir, name), version.Contents, 0600); err != nil {
			return ""
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	git := exec.CommandContext(ctx, "git", "--no-pager", "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--", "before", "after")
	git.Dir = dir
	var output limitedBuffer
	output.max = 8 << 10
	git.Stdout = &output
	err = git.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return ""
	}
	return output.String()
}

func readVersion(root *os.Root, path string) (fileVersion, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileVersion{}, nil
	}
	if err != nil {
		return fileVersion{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEditBytes {
		return fileVersion{}, errors.New("file must be regular and at most 2 MiB")
	}
	file, err := root.Open(path)
	if err != nil {
		return fileVersion{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxEditBytes+1))
	if err == nil && len(data) > maxEditBytes {
		err = errors.New("file exceeds 2 MiB")
	}
	return fileVersion{Exists: true, Mode: info.Mode().Perm(), Contents: data}, err
}

func (p *Project) applyChange(path string, expected, replacement fileVersion) error {
	target, err := p.resolve(path, true)
	if err != nil {
		return err
	}
	if target != filepath.Join(p.Root, filepath.Clean(path)) {
		return errors.New("file edits through symlinks are unsupported")
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	path = filepath.Clean(path)
	current, err := readVersion(root, path)
	if err != nil {
		return err
	}
	if current.Exists != expected.Exists || current.Mode != expected.Mode || !bytes.Equal(current.Contents, expected.Contents) {
		return fmt.Errorf("%s changed since the preview; no change applied", path)
	}
	if !replacement.Exists {
		return root.Remove(path)
	}
	tempPath := filepath.Join(filepath.Dir(path), ".mrcode-"+rand.Text())
	tmp, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tempPath)
	if _, err = tmp.Write(replacement.Contents); err == nil {
		err = tmp.Chmod(replacement.Mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if !expected.Exists {
		return root.Link(tempPath, path)
	}
	current, err = readVersion(root, path)
	if err != nil {
		return err
	}
	if !current.Exists || current.Mode != expected.Mode || !bytes.Equal(current.Contents, expected.Contents) {
		return fmt.Errorf("%s changed while preparing the edit; no change applied", path)
	}
	return root.Rename(tempPath, path)
}

func (p *Project) edit(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var args struct {
		Path    string
		Content *string
		Old     *string
		New     string
	}
	if err := json.Unmarshal(b, &args); err != nil {
		return agent.ToolResult{}, err
	}
	first, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(args.Path)), "/")
	if strings.EqualFold(first, ".git") {
		return agent.ToolResult{}, errors.New("Git metadata cannot be edited with project file tools")
	}
	target, err := p.resolve(args.Path, true)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if target != filepath.Join(p.Root, filepath.Clean(args.Path)) {
		return agent.ToolResult{}, errors.New("file edits through symlinks are unsupported")
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	before, err := readVersion(root, filepath.Clean(args.Path))
	root.Close()
	if err != nil {
		return agent.ToolResult{}, err
	}
	after := before
	if args.Old != nil && *args.Old != "" && args.Content == nil {
		if !before.Exists || strings.Count(string(before.Contents), *args.Old) != 1 {
			return agent.ToolResult{}, errors.New("old text must match exactly once; read the current file and choose a unique passage")
		}
		after.Contents = []byte(strings.Replace(string(before.Contents), *args.Old, args.New, 1))
	} else if args.Content != nil && args.Old == nil {
		after.Contents = []byte(*args.Content)
		if !before.Exists {
			after.Exists, after.Mode = true, 0644
		}
	} else {
		return agent.ToolResult{}, errors.New("provide replacement content or a nonempty old text and new text")
	}
	if len(after.Contents) > maxEditBytes {
		return agent.ToolResult{}, errors.New("file exceeds 2 MiB write limit")
	}
	if before.Exists && bytes.Equal(before.Contents, after.Contents) {
		return agent.ToolResult{Content: "File already has the requested contents."}, nil
	}
	if !p.TrustedEdits && p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("writes disabled: no owner approval handler configured")
	}
	detail := fmt.Sprintf("Path: %s\nBefore: %d bytes · After: %d bytes", args.Path, len(before.Contents), len(after.Contents))
	if !p.TrustedEdits {
		if diff := previewChange(ctx, before, after); diff != "" {
			detail += "\n" + diff
		}
		ok, err := p.ApproveCommand(ctx, "Edit file", detail)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "Owner denied file write", IsError: true}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	var record string
	if p.StateDir != "" {
		dir := filepath.Join(p.StateDir, "edits")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return agent.ToolResult{}, err
		}
		file, err := os.CreateTemp(dir, ".pending-*")
		if err != nil {
			return agent.ToolResult{}, err
		}
		defer os.Remove(file.Name())
		err = json.NewEncoder(file).Encode(fileChange{Path: filepath.Clean(args.Path), Before: before, After: after})
		if err == nil {
			err = file.Sync()
		}
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return agent.ToolResult{}, err
		}
		record = filepath.Join(dir, fmt.Sprintf("%019d-%s.json", time.Now().UnixNano(), filepath.Base(file.Name())))
		if err := os.Rename(file.Name(), record); err != nil {
			return agent.ToolResult{}, err
		}
	}
	if err := p.applyChange(args.Path, before, after); err != nil {
		if record != "" {
			_ = os.Remove(record)
		}
		return agent.ToolResult{}, err
	}
	add, rem := diffStats(string(before.Contents), string(after.Contents))
	detail = fmt.Sprintf("Wrote %s (%d bytes)", args.Path, len(after.Contents))
	if add > 0 || rem > 0 {
		detail += fmt.Sprintf(" [+%d -%d]", add, rem)
	}
	return agent.ToolResult{Content: detail}, nil
}

func diffStats(old, new string) (int, int) {
	oldLines := strings.Split(old, "\n")
	newLines := strings.Split(new, "\n")
	rem := len(oldLines)
	add := len(newLines)
	if rem > add {
		rem -= add
	} else {
		add -= rem
		rem = 0
	}
	return add, rem
}

// Rewind only acts on the named file and compares its recorded state before restoring.
func (p *Project) Rewind(redo bool, confirm string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(p.StateDir, "edits"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(p.StateDir, "edits", entry.Name()))
		if err != nil {
			return "", err
		}
		var change fileChange
		if err := json.Unmarshal(data, &change); err != nil {
			return "", err
		}
		expected, replacement, command := change.After, change.Before, "/undo"
		if redo {
			expected, replacement, command = replacement, expected, "/redo"
		}
		if confirm == "" {
			action := fmt.Sprintf("Restore %d bytes", len(replacement.Contents))
			if !replacement.Exists {
				action = "Remove the file created by Mr. Code"
			}
			return fmt.Sprintf("%s: %s. Apply with %s %s\nThis restores the latest recorded file edit only.\n%s", change.Path, action, command, entry.Name(), previewChange(context.Background(), expected, replacement)), nil
		}
		if entry.Name() != confirm {
			return "", errors.New("the latest edit changed; open a fresh preview")
		}
		if err := p.applyChange(change.Path, expected, replacement); err != nil {
			return "", err
		}
		return "Restored " + change.Path, nil
	}
	return "", errors.New("no recorded file edits in this project")
}
