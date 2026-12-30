package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

type fileVersion struct {
	Exists   bool
	Mode     os.FileMode
	Contents []byte
}

type fileChange struct {
	Path          string
	Before, After fileVersion
	Undone        bool      `json:",omitempty"`
	UndoneAt      time.Time `json:",omitzero"`
}

// ChangeCut ends a change too long to show whole.
const ChangeCut = "(The change is longer than this view shows.)"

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
		return "(The changed lines cannot be shown here: git did not answer.)"
	}
	// git's header names the two temporary copies, which tell nothing.
	if _, lines, ok := strings.Cut(output.String(), "\n@@ "); ok {
		if output.truncated {
			lines += "\n" + ChangeCut
		}
		return "@@ " + lines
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
	if !info.Mode().IsRegular() || info.Size() > int64(Limits.EditKB<<10) {
		return fileVersion{}, errors.New("file must be regular and at most " + kbText(Limits.EditKB))
	}
	file, err := root.Open(path)
	if err != nil {
		return fileVersion{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(Limits.EditKB<<10)+1))
	if err == nil && len(data) > Limits.EditKB<<10 {
		err = errors.New("file exceeds " + kbText(Limits.EditKB))
	}
	return fileVersion{Exists: true, Mode: info.Mode().Perm(), Contents: data}, err
}

// sameMode compares permissions as this system keeps them: Windows has only
// read-only or not.
func sameMode(a, b os.FileMode) bool {
	if runtime.GOOS == "windows" {
		return a&0o200 == b&0o200
	}
	return a == b
}

func (p *Project) applyChange(path string, expected, replacement fileVersion) error {
	path = p.ProjectPath(path)
	target, err := p.resolve(path, true)
	if err != nil {
		return err
	}
	OwnWrite(target)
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
	if current.Exists != expected.Exists || !sameMode(current.Mode, expected.Mode) || !bytes.Equal(current.Contents, expected.Contents) {
		return fmt.Errorf("%s %w", path, errChanged)
	}
	if !replacement.Exists {
		return root.Remove(path)
	}
	if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return placeFile(root, path, replacement, expected.Exists, func() error {
		current, err := readVersion(root, path)
		if err != nil {
			return err
		}
		if !current.Exists || !sameMode(current.Mode, expected.Mode) || !bytes.Equal(current.Contents, expected.Contents) {
			return fmt.Errorf("%s changed while preparing the edit; no change applied", path)
		}
		return nil
	})
}

var errChanged = errors.New("changed since the preview; no change applied")

// placeFile writes a file whole: to a new file of its own beside it, then in
// its place. One that exists is replaced only while unchanged says it is still
// the one expected; one that should not exist is never written over.
func placeFile(root *os.Root, path string, want fileVersion, exists bool, unchanged func() error) error {
	tempPath := filepath.Join(filepath.Dir(path), ".mrcode-"+rand.Text())
	tmp, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tempPath)
	if _, err = tmp.Write(want.Contents); err == nil {
		err = tmp.Chmod(want.Mode)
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
	if !exists {
		err := root.Link(tempPath, path)
		if err == nil || errors.Is(err, os.ErrExist) {
			return err
		}
		// Some disks (exFAT, a network folder) know no links.
		file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, want.Mode)
		if err != nil {
			return err
		}
		_, err = file.Write(want.Contents)
		if err = errors.Join(err, file.Close()); err != nil {
			_ = root.Remove(path)
		}
		return err
	}
	if err := unchanged(); err != nil {
		return err
	}
	return root.Rename(tempPath, path)
}

const UncoveredEdit = "This file is excluded from undo. Earlier steps stay in history."

var errUncovered = errors.New(UncoveredEdit)

func (p *Project) edit(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var args struct {
		Path    string
		Content *string
		Old     *string
		New     *string
		All     bool
	}
	if p.Launch {
		return agent.ToolResult{Content: "No project is open: this is the home folder, which is never changed as a project. Call open_project with the project's folder first.", IsError: true}, nil
	}
	if err := json.Unmarshal(b, &args); err != nil {
		return agent.ToolResult{}, err
	}
	if other, rel, err := p.otherFolder(args.Path); err != nil {
		return agent.ToolResult{Content: err.Error(), IsError: true}, nil
	} else if other != nil {
		return p.editThere(ctx, other, rel, b)
	}
	args.Path = p.ProjectPath(args.Path)
	if slices.ContainsFunc(strings.Split(filepath.ToSlash(filepath.Clean(args.Path)), "/"), func(part string) bool { return strings.EqualFold(part, ".git") }) {
		return agent.ToolResult{}, errors.New("Git metadata cannot be edited with project file tools")
	}
	target, err := p.resolve(args.Path, true)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if target != filepath.Join(p.Root, filepath.Clean(args.Path)) {
		return agent.ToolResult{}, errors.New("file edits through symlinks are unsupported")
	}
	// Before it is read: what an edit answers would tell what is in it.
	if rel := filepath.Clean(args.Path); !filepath.IsAbs(rel) && p.Private(rel) {
		return agent.ToolResult{Content: "blocked: the owner keeps this file private", IsError: true}, nil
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
	if args.Old != nil && *args.Old != "" && args.New != nil && args.Content == nil {
		count, held := 0, string(before.Contents)
		if before.Exists {
			count = strings.Count(held, *args.Old)
			// Windows line ends and spaces at the end of a line are not seen in
			// what was read, so the passage may come back without them.
			windows := bytes.Contains(before.Contents, []byte("\r\n"))
			if passage := LooseEnds(*args.Old); passage != nil && (count == 0 || windows) {
				if places := passage.FindAllIndex(before.Contents, -1); len(places) > 0 {
					old, now := string(before.Contents[places[0][0]:places[0][1]]), *args.New
					if windows {
						now = strings.ReplaceAll(strings.ReplaceAll(now, "\r\n", "\n"), "\n", "\r\n")
					}
					count = len(places)
					if args.All {
						held = passage.ReplaceAllLiteralString(held, old)
					}
					args.Old, args.New = &old, &now
				}
			}
		}
		switch {
		case args.All && count > 0:
			after.Contents = []byte(strings.ReplaceAll(held, *args.Old, *args.New))
		case !before.Exists:
			return agent.ToolResult{}, fmt.Errorf("there is no file %s; write_file makes a new one", args.Path)
		case count == 0:
			return agent.ToolResult{}, errors.New("the old text is not in the file as it is now" + partsAt(held, *args.Old) + ". Send a shorter passage as it stands, or the whole file with write_file")
		case count > 1:
			return agent.ToolResult{}, fmt.Errorf("old text must match exactly once (it matches %d times); choose a longer passage, or set all true to replace every one", count)
		default:
			after.Contents = []byte(strings.Replace(held, *args.Old, *args.New, 1))
		}
	} else if args.Content != nil && args.Old == nil && args.New == nil && !args.All {
		after.Contents = []byte(*args.Content)
		if !before.Exists {
			after.Exists, after.Mode = true, 0644
		}
	} else {
		return agent.ToolResult{}, errors.New("provide replacement content or a nonempty old text and new text")
	}
	if len(after.Contents) > Limits.EditKB<<10 {
		return agent.ToolResult{}, errors.New("file exceeds the " + kbText(Limits.EditKB) + " write limit")
	}
	if before.Exists && bytes.Equal(before.Contents, after.Contents) {
		return agent.ToolResult{Content: "File already has the requested contents."}, nil
	}
	if IsRecordFile(args.Path) {
		_, was := SplitRecord(string(before.Contents))
		if _, now := SplitRecord(string(after.Contents)); was != now {
			return agent.ToolResult{Content: "Not changed: MRCODE.md between " + RecordStart + " and " + RecordEnd + " is the program's record.\nChange the rules around it. The plan changes through propose_plan.", IsError: true}, nil
		}
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("writes disabled: no owner approval handler configured")
	}
	detail := fmt.Sprintf("Path: %s\nBefore: %d bytes · After: %d bytes", args.Path, len(before.Contents), len(after.Contents))
	rel := filepath.ToSlash(filepath.Clean(args.Path))
	var start *stepStart
	if p.checkpointsOn() {
		start, err = p.beginStep(ctx)
		if err != nil {
			return agent.ToolResult{}, err
		}
		limit := Limits.CheckpointFileMB << 20
		uncovered := generatedPath(rel) || start.unheld[rel] || limit > 0 && max(len(before.Contents), len(after.Contents)) > limit
		if !before.Exists && !uncovered {
			_, err := p.shadowGit(ctx, []byte(rel+"\x00"), "check-ignore", "-z", "--stdin")
			var exit *exec.ExitError
			if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
				return agent.ToolResult{}, err
			}
			uncovered = err == nil
		}
		if uncovered {
			detail += "\n" + UncoveredEdit
		}
	}
	diff := previewChange(ctx, before, after)
	if diff != "" {
		detail += "\n" + diff
	}
	ok, err := p.ApproveCommand(ctx, "Edit file", p.secrets.hide(detail))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: p.Denied("file write"), IsError: true}, nil
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	var record string
	// Without the checkpoint store (no git), the edit keeps its own record.
	if p.StateDir != "" && start == nil {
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
	if start != nil {
		lost := p.keepStep(context.WithoutCancel(ctx), "edit: "+rel, start, rel)
		if errors.Is(lost, errUncovered) {
			detail += "\n" + UncoveredEdit
		} else if lost != nil {
			return agent.ToolResult{Content: detail + "\n" + undoLost(lost), IsError: true}, nil
		}
	}
	if !strings.HasPrefix(diff, "@@ ") {
		diff = "" // git's words about a file it cannot show, not its lines
	}
	return agent.ToolResult{Content: detail + p.editErrors(ctx, args.Path), Change: p.secrets.hide(diff)}, nil
}

// diffStats counts the lines a change adds and removes.
// shortcut: a line that only moved counts as no change, use git's count if that matters
func diffStats(old, new string) (add, rem int) {
	lines := map[string]int{}
	for line := range strings.Lines(old) {
		lines[strings.TrimSuffix(line, "\n")]++
	}
	for line := range strings.Lines(new) {
		lines[strings.TrimSuffix(line, "\n")]--
	}
	for _, n := range lines {
		add, rem = add+max(-n, 0), rem+max(n, 0)
	}
	return add, rem
}

// RewindPreview shows the latest recorded edit and the id that restores it.
func (p *Project) RewindPreview(redo bool, candidates ...*[]string) (string, string, error) {
	var preview string
	var err error
	if len(candidates) > 0 && p.checkpointsOn() {
		preview, err = p.rewindStep(redo, "", candidates[0])
	} else {
		preview, err = p.Rewind(redo, "")
	}
	if err != nil || preview == "" {
		return preview, "", err
	}
	head, rest, _ := strings.Cut(preview, "\n")
	i := strings.LastIndex(head, " Apply with ")
	if i < 0 {
		return preview, "", nil
	}
	fields := strings.Fields(head[i:])
	if len(fields) != 4 {
		return preview, "", errors.New("incomplete undo preview")
	}
	return head[:i] + "\n" + rest, fields[3], nil
}

// Rewind undoes (or redoes) the latest step that changed files, after a
// preview; files changed by hand since are left as they are.
func (p *Project) Rewind(redo bool, confirm string) (string, error) {
	if p.checkpointsOn() {
		return p.rewindStep(redo, confirm, nil)
	}
	if p.StateDir == "" {
		return "", errors.New("no recorded file edits in this project")
	}
	dir := filepath.Join(p.StateDir, "edits")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// From the newest back to the last edit still in place: what is before it
	// cannot be the next to undo, nor be redone over it.
	var steps []checkpointStep
	changes := map[string]fileChange{}
	for i := len(entries) - 1; i >= 0; i-- {
		name := entries[i].Name()
		if !entries[i].Type().IsRegular() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		var change fileChange
		if err := json.Unmarshal(data, &change); err != nil {
			return "", err
		}
		changes[name] = change
		steps = append([]checkpointStep{{ID: name, Undone: change.Undone, UndoneAt: change.UndoneAt}}, steps...)
		if !change.Undone {
			break
		}
	}
	at := latestStep(steps, redo)
	if at < 0 {
		if redo {
			return "", errors.New("nothing undone to redo")
		}
		return "", errors.New("no recorded file edits in this project")
	}
	name := steps[at].ID
	change := changes[name]
	expected, replacement, command := change.After, change.Before, "/undo"
	if redo {
		expected, replacement, command = replacement, expected, "/redo"
	}
	if confirm == "" {
		action := fmt.Sprintf("Restore %d bytes", len(replacement.Contents))
		if !replacement.Exists {
			action = "Remove the file created by Mr. Code"
		}
		return fmt.Sprintf("%s: %s. Apply with %s %s\nThis restores the latest recorded file edit only.\n%s", change.Path, action, command, name, previewChange(context.Background(), expected, replacement)), nil
	}
	if name != confirm {
		return "", errors.New("the latest edit changed; open a fresh preview")
	}
	if err := p.applyChange(change.Path, expected, replacement); errors.Is(err, errChanged) {
		return "", fmt.Errorf("%s was changed by hand after this edit, so it is left as it is", change.Path)
	} else if err != nil {
		return "", err
	}
	change.Undone, change.UndoneAt = !redo, time.Now()
	data, err := json.Marshal(change)
	if err == nil {
		err = writeFileAtomic(filepath.Join(dir, name), data)
	}
	if err != nil {
		return "", fmt.Errorf("%s was restored, but the undo history could not be saved: %w", change.Path, err)
	}
	return "Restored " + change.Path, nil
}

// CopiedFile is one file a separate copy brings back: its contents and mode,
// or Gone when the copy removed it.
type CopiedFile struct {
	Data []byte
	Mode os.FileMode
	Gone bool
	// Link says it is a link, and Data where it leads.
	Link bool
}

// BringIn writes files from a separate copy into the project as one step,
// so /undo takes all of them back together.
func (p *Project) BringIn(ctx context.Context, label string, files map[string]CopiedFile) error {
	files = maps.Clone(files)
	maps.DeleteFunc(files, func(rel string, file CopiedFile) bool {
		path := filepath.Join(p.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(path)
		return err == nil && !file.Gone && !file.Link && bytes.Equal(data, file.Data) && p.modeOf(rel) == file.Mode.Perm()
	})
	if len(files) == 0 {
		return nil // the project has them already
	}
	err, lost := p.recordStep(ctx, label, func() error {
		for rel, file := range files {
			path := filepath.Join(p.Root, filepath.FromSlash(rel))
			if !strings.HasPrefix(path, p.Root+string(filepath.Separator)) {
				return fmt.Errorf("%s is outside the project", rel)
			}
			if file.Gone {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if file.Link {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
				if err := os.Symlink(string(file.Data), path); err != nil {
					return err
				}
				continue
			}
			if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
			if err := writeProjectFile(path, file.Data); err != nil {
				return err
			}
			if err := os.Chmod(path, file.Mode.Perm()); err != nil {
				return err
			}
		}
		return nil
	}, slices.Collect(maps.Keys(files))...)
	if lost != nil {
		return errors.Join(err, errors.New(undoLost(lost)))
	}
	return err
}

// LooseEnds matches a passage whatever spaces and line end each of its lines
// has in the file. A passage of nothing but spaces matches nothing.
func LooseEnds(passage string) *regexp.Regexp {
	if strings.TrimSpace(passage) == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(passage, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i < len(lines)-1 {
			line = strings.TrimRight(line, " \t")
		}
		lines[i] = regexp.QuoteMeta(line)
	}
	return regexp.MustCompile(strings.Join(lines, "[ \\t]*\\r?\\n"))
}

// partsAt says at which line of the file a passage stops fitting, where it
// fits longest; nothing when none of it does. It never shows the line, which
// may hold a key.
func partsAt(held, passage string) string {
	clean := func(text string) []string {
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " \t")
		}
		return lines
	}
	file, sent, most, line := clean(held), clean(strings.Trim(passage, "\r\n")), 0, 0
	for at := range file {
		fits := 0
		for fits < len(sent) && at+fits < len(file) && file[at+fits] == sent[fits] {
			fits++
		}
		if fits > most && strings.TrimSpace(strings.Join(sent[:fits], "")) != "" {
			most, line = fits, at+fits+1
		}
	}
	if most == 0 || most == len(sent) {
		return ""
	}
	return fmt.Sprintf(": its first %d lines fit, then it differs at line %d of the file", most, line)
}
