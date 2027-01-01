package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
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

// A copy of the project is where Mr. Code tries what must never happen to the
// real one: taking a task's work away, or planting a mistake.

// linkedDirs hold what a build reads and never owns: a copy links to them.
// shortcut: a command in a copy that writes into one writes the project's own.
var linkedDirs = []string{"node_modules", "bower_components", "vendor", ".pnpm-store", ".yarn", ".venv", "venv", "Pods"}

// Copy puts the project's files in a new temp folder, without its history and
// without what a build made. Private files are linked, never copied. done
// removes the folder.
func (p *Project) Copy(ctx context.Context) (dir string, done func(), err error) {
	names, err := p.projectFiles(ctx, "")
	if err != nil {
		return "", nil, err
	}
	if dir, err = os.MkdirTemp("", copyPrefix); err != nil {
		return "", nil, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", nil, err
	}
	done = func() { _ = os.RemoveAll(dir) }
	own := map[string]bool{}
	ownDirs := map[string]bool{}
	for _, name := range names {
		own[name] = true
		for up := filepath.ToSlash(filepath.Dir(name)); up != "."; up = filepath.ToSlash(filepath.Dir(up)) {
			ownDirs[up] = true
		}
	}
	state := resolvedPath(p.StateDir)
	limit := int64(Limits.CheckpointFileMB) << 20
	err = filepath.WalkDir(p.Root, func(full string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || full == p.Root {
			return nil
		}
		rel, _ := filepath.Rel(p.Root, full)
		slash, to := filepath.ToSlash(rel), filepath.Join(dir, rel)
		if d.IsDir() {
			switch {
			case p.StateDir != "" && resolvedPath(full) == state, slices.Contains([]string{".git", ".hg", ".svn", ".mrcode"}, d.Name()):
				return filepath.SkipDir
			case slices.Contains(linkedDirs, d.Name()) && !ownDirs[slash]:
				if err := linkFolder(full, to); err != nil {
					return err
				}
				return filepath.SkipDir
			case skippedDir(d.Name()) && !ownDirs[slash]:
				return filepath.SkipDir
			}
			mode := os.FileMode(0o700)
			if info, err := d.Info(); err == nil {
				mode |= info.Mode().Perm()
			}
			return os.MkdirAll(to, mode)
		}
		if p.Private(slash) {
			return linkFile(full, to)
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if target, err := os.Readlink(full); err == nil {
				// A whole path into the project leads into the copy instead.
				if inside, err := filepath.Rel(p.Root, target); err == nil && filepath.IsAbs(target) && filepath.IsLocal(inside) {
					target = filepath.Join(dir, inside)
				}
				if info.Mode()&os.ModeIrregular != 0 { // Windows' own link to a folder
					if strings.HasPrefix(target, dir+string(filepath.Separator)) {
						// It must be there, or Windows makes a link to a file.
						if err := os.MkdirAll(target, 0o700); err != nil {
							return err
						}
					}
					if symlink(target, to) == nil || junction(target, to) == nil {
						return nil
					}
					return linkFolder(full, to)
				}
				return symlink(target, to)
			}
			return nil
		}
		if !info.Mode().IsRegular() || !own[slash] && (generatedPath(slash) || limit > 0 && info.Size() > limit) {
			return nil
		}
		return copyFile(full, to, info.Mode().Perm())
	})
	if err != nil {
		done()
		return "", nil, err
	}
	return dir, done, nil
}

// symlink can be refused: Windows allows it only in Developer Mode or to an
// administrator.
var symlink = os.Symlink

// junction is Windows' own link to a folder, which needs no such right. What
// is a link inside the folder stays one.
func junction(full, to string) error {
	if runtime.GOOS != "windows" {
		return errors.ErrUnsupported
	}
	quoted := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "''") + "'" }
	return exec.Command(WindowsShell(), "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand",
		encodedScript("$ErrorActionPreference = 'Stop'; [void](New-Item -ItemType Junction -Path "+quoted(to)+" -Target "+quoted(full)+")")).Run()
}

// linkFolder gives the copy a folder a build only reads, copied where no link
// can be made. A copy without it would fail for a reason of its own.
func linkFolder(full, to string) error {
	if symlink(full, to) == nil || junction(full, to) == nil {
		return nil
	}
	if err := os.CopyFS(to, os.DirFS(full)); err != nil {
		return fmt.Errorf("%s can be neither linked nor copied (on Windows, Developer Mode allows links): %w", filepath.Base(full), err)
	}
	return nil
}

// linkFile gives the copy a private file without writing its text again.
func linkFile(full, to string) error {
	if symlink(full, to) == nil {
		return nil
	}
	if err := os.Link(full, to); err != nil {
		return fmt.Errorf("%s cannot be linked (on Windows, Developer Mode allows links): %w", filepath.Base(full), err)
	}
	return nil
}

func copyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// RunInCopy runs a command the owner already approved for the project in a
// copy of it.
func (p *Project) RunInCopy(ctx context.Context, dir, command string) (agent.ToolResult, error) {
	command = p.inCopy(command, dir)
	if p.SandboxImage == "" {
		command = "cd " + shellQuote(dir) + "\n" + command
	}
	defer p.clearPlace(dir)
	return p.RunCommand(context.WithValue(PlanCheck(ProofCommand(ctx)), copyKey{}, dir), command, 0)
}

// TryInCopy runs an ordinary command in a copy: the owner's rules and card
// decide, as for any other, and the card says where it runs and how long.
func (p *Project) TryInCopy(ctx context.Context, dir, command string, network bool, limit time.Duration) (agent.ToolResult, error) {
	if network {
		ctx = context.WithValue(ctx, networkKey{}, true)
	}
	defer p.clearPlace(dir)
	return p.RunCommand(context.WithValue(context.WithValue(ctx, copyKey{}, dir), trialKey{}, dir), p.inCopy(command, dir), limit)
}

// inCopy points a command's full paths into the project at the copy.
// shortcut: a path the command puts together while it runs is not seen here;
// the sandbox stops that one, and with none it is only told afterwards.
func (p *Project) inCopy(command, dir string) string {
	roots := []string{p.Root, filepath.ToSlash(p.Root)}
	if short, linked := strings.CutPrefix(p.Root, "/private/"); linked && runtime.GOOS == "darwin" {
		roots = append(roots, "/"+short) // /tmp and /var are links there
	}
	for _, root := range roots {
		if filepath.Dir(root) == root {
			continue // a whole disk: every path would match
		}
		out, rest := "", command
		for {
			at := strings.Index(rest, root)
			if at < 0 {
				break
			}
			end := at + len(root)
			if pathGoesOn.MatchString(rest[end:]) || pathBefore.MatchString(out+rest[:at]) {
				out += rest[:end]
			} else {
				out += rest[:at] + dir
			}
			rest = rest[end:]
		}
		command = out + rest
	}
	return command
}

// Another path that only begins or ends like the project's.
var (
	pathGoesOn = regexp.MustCompile(`^[\w.-]`)
	pathBefore = regexp.MustCompile(`[\w./\\-]$`)
)

// Received keeps in a copy only what ships and the installed packages a build
// made or linked there, where the account that made it has no more rights than
// any other: what others cannot read there cannot be read. locked are those
// files. rights is false where this system cannot show that.
func (p *Project) Received(dir string, ships []string) (string, func(), []string, bool, error) {
	done := func() { Unlock(dir); _ = os.RemoveAll(dir) }
	rights := p.othersRights()
	var locked []string
	folders := map[string]os.FileMode{}
	kept := map[string]bool{}
	err := filepath.WalkDir(dir, func(full string, d os.DirEntry, err error) error {
		if err != nil || full == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, full)
		slash := filepath.ToSlash(rel)
		if slices.Contains(linkedDirs, d.Name()) {
			kept[slash] = true
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !NamedBy(ships, slash) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// A link to a place on this computer leads nowhere for who gets it.
			if target, err := os.Readlink(full); err == nil && !filepath.IsAbs(target) {
				kept[slash] = true
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		kept[slash] = true
		for up := filepath.Dir(rel); up != "."; up = filepath.Dir(up) {
			if info, err := os.Stat(filepath.Join(dir, up)); err == nil {
				folders[up] = info.Mode().Perm()
			}
		}
		if !rights {
			return nil
		}
		if info.Mode().Perm()&0o004 == 0 {
			locked = append(locked, slash)
		}
		return os.Chmod(full, info.Mode().Perm()&0o007<<6)
	})
	if err == nil {
		err = filepath.WalkDir(dir, func(full string, d os.DirEntry, err error) error {
			if err != nil || full == dir {
				return err
			}
			rel, _ := filepath.Rel(dir, full)
			slash := filepath.ToSlash(rel)
			if kept[slash] {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		})
	}
	var empty []string
	if err == nil {
		err = filepath.WalkDir(dir, func(full string, d os.DirEntry, err error) error {
			if err != nil || full == dir || !d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(dir, full)
			slash := filepath.ToSlash(rel)
			if kept[slash] {
				return filepath.SkipDir
			}
			empty = append(empty, full)
			return nil
		})
	}
	for i := len(empty) - 1; err == nil && i >= 0; i-- {
		_ = os.Remove(empty[i])
	}
	if err != nil {
		done()
		return "", nil, nil, false, err
	}
	if rights {
		// The deepest first: a closed folder hides what is under it.
		names := slices.Sorted(maps.Keys(folders))
		slices.Reverse(names)
		for _, rel := range names {
			if mode := folders[rel]; mode&0o005 != 0o005 {
				locked = append(locked, filepath.ToSlash(rel)+"/")
				if err := os.Chmod(filepath.Join(dir, rel), mode&0o007<<6); err != nil {
					done()
					return "", nil, nil, false, err
				}
			}
		}
	}
	return dir, done, locked, rights, nil
}

// Unlock gives the account back its rights over a received folder.
func Unlock(dir string) {
	_ = filepath.WalkDir(dir, func(full string, d os.DirEntry, _ error) error {
		if d != nil && d.Type()&os.ModeSymlink == 0 {
			_ = os.Chmod(full, 0o700)
		}
		return nil
	})
}

// othersRights reports whether what a file lets others do can be tried here:
// not on Windows, as root or in a container, nor where every new file is closed
// to others.
func (p *Project) othersRights() bool {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 || p.SandboxImage != "" {
		return false
	}
	dir, err := os.MkdirTemp("", copyPrefix)
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "new")
	if os.WriteFile(name, nil, 0o666) != nil {
		return false
	}
	info, err := os.Stat(name)
	return err == nil && info.Mode().Perm()&0o004 != 0
}

// clearPlace removes the empty folder Linux's sandbox leaves where it showed
// the copy.
func (p *Project) clearPlace(dir string) {
	if _, own := otherProjects(p.Root); own != "" && runtime.GOOS == "linux" {
		_ = os.Remove(filepath.Join(own, "tmp", filepath.Base(dir)))
	}
}

// trialKey marks a command tried in a copy.
type trialKey struct{}

// copyKey carries the copy a command runs in: the sandbox opens it beside the
// project, and a container gets it in the project's place.
type copyKey struct{}

func (p *Project) sandboxFolders(ctx context.Context, folders []string) (string, []string) {
	dir, _ := ctx.Value(copyKey{}).(string)
	if dir == "" {
		return p.Root, folders
	}
	// A check in a copy is boxed around the copy alone: the project stays out of reach.
	return dir, folders
}

// linkVolumes show a container the installed packages a copy links to, read
// only, where the links point.
func linkVolumes(dir string) (args []string) {
	if !strings.HasPrefix(filepath.Base(dir), copyPrefix) || runtime.GOOS == "windows" {
		return nil
	}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink == 0 || !slices.Contains(linkedDirs, d.Name()) {
			return nil
		}
		if to, err := os.Readlink(path); err == nil && filepath.IsAbs(to) && !strings.Contains(to, ":") {
			args = append(args, "--volume", to+":"+to+":ro")
		}
		return nil
	})
	return args
}

const copyPrefix = "mrcode-copy-"

const startRefs = "refs/mrcode/start/"

// KeepFiles stores the project's files as they are now and returns the name
// they are kept under, or "" where nothing can be stored.
func (p *Project) KeepFiles(ctx context.Context) string {
	if p.StateDir == "" || p.Launch {
		return ""
	}
	release, err := p.holdHistory()
	if err != nil {
		return ""
	}
	defer release()
	if !p.checkpointsOn() {
		kept, err := p.keepPlain(ctx)
		if err != nil {
			return ""
		}
		return kept
	}
	if _, err := os.Stat(filepath.Join(p.checkpointDir(), "HEAD")); err != nil {
		if _, _, err := p.snapshot(ctx); err != nil { // the first makes the store
			return ""
		}
	}
	before, err := p.unheldFiles(ctx)
	if err != nil {
		return ""
	}
	tree, _, err := p.snapshot(ctx)
	if err != nil {
		return ""
	}
	if _, err := p.shadowGit(ctx, nil, "update-ref", startRefs+time.Now().Format("20060102")+"-"+tree, tree); err != nil {
		return ""
	}
	// What the tree could not hold, so PutBack never takes it for absent. A
	// file that was not there before the snapshot was written beside it, by
	// another Coder: it is new, not left out.
	unheld, err := p.unheldFiles(ctx)
	if err != nil {
		return ""
	}
	maps.DeleteFunc(unheld, func(name string, _ bool) bool { return !before[name] })
	if len(unheld) == 0 {
		if err := os.Remove(filepath.Join(p.plainDir(), tree+".left")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ""
		}
	} else {
		data, err := json.Marshal(slices.Sorted(maps.Keys(unheld)))
		if err == nil {
			err = os.MkdirAll(p.plainDir(), 0o700)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(p.plainDir(), tree+".left"), data, 0o600)
		}
		if err != nil {
			return ""
		}
	}
	return tree
}

// PutBack gives the named files in a copy the content they were kept with; a
// file that was not there then is removed.
func (p *Project) PutBack(ctx context.Context, dir, kept string, names []string) error {
	if list, plain := strings.CutPrefix(kept, plainKept); plain {
		return p.putBackPlain(dir, list, names)
	}
	if _, err := p.shadowGit(ctx, nil, "cat-file", "-e", kept); err != nil {
		return err
	}
	var left []string
	if data, err := os.ReadFile(filepath.Join(p.plainDir(), kept+".left")); err == nil {
		if err := json.Unmarshal(data, &left); err != nil {
			return err
		}
	}
	for _, name := range names {
		to := filepath.Join(dir, filepath.FromSlash(name))
		listed, err := p.shadowGit(ctx, nil, "ls-tree", "-z", kept, "--", name)
		if err != nil {
			return err
		}
		if len(listed) == 0 && slices.Contains(left, name) {
			return fmt.Errorf("%s was not kept: it is private, or over checkpoint_file_mb", name)
		}
		if len(listed) == 0 {
			if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		data, err := p.shadowGit(ctx, nil, "cat-file", "blob", kept+":"+name)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if bytes.HasPrefix(listed, []byte("100755")) {
			mode = 0o700
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		info, err := os.Lstat(to)
		if err == nil && info.Mode().IsRegular() {
			mode = info.Mode().Perm()
		} else if err == nil {
			// Never written through a link, which may lead out of the copy.
			if err := os.Remove(to); err != nil {
				return err
			}
		}
		if bytes.HasPrefix(listed, []byte("120000")) {
			if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Symlink(string(data), to); err != nil {
				return err
			}
			continue
		}
		if err := os.WriteFile(to, data, mode); err != nil {
			return err
		}
	}
	return nil
}

// plainKept marks files kept without git: a list of names, each with the
// name its content is stored under, or "" for a file too large to keep.
const plainKept = "files:"

func (p *Project) plainDir() string { return filepath.Join(p.StateDir, "kept-files") }

func (p *Project) keepPlain(ctx context.Context) (string, error) {
	names, err := p.projectFiles(ctx, "")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(p.plainDir(), 0o700); err != nil {
		return "", err
	}
	p.dropPlain()
	limit := int64(Limits.CheckpointFileMB) << 20
	list := map[string]string{}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		full := filepath.Join(p.Root, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || p.Private(name) || limit > 0 && info.Size() > limit {
			list[name] = ""
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return "", err
		}
		if list[name], err = p.storePlain(data); err != nil {
			return "", err
		}
	}
	data, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	sum, err := p.storePlain(data)
	return plainKept + sum, err
}

// storePlain keeps content under its own sum, once, and marks it as used now.
func (p *Project) storePlain(data []byte) (string, error) {
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	path, now := filepath.Join(p.plainDir(), sum), time.Now()
	if os.Chtimes(path, now, now) == nil {
		return sum, nil
	}
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return "", err
	}
	return sum, os.Rename(path+".new", path)
}

func (p *Project) putBackPlain(dir, kept string, names []string) error {
	data, err := os.ReadFile(filepath.Join(p.plainDir(), kept))
	if err != nil {
		return err
	}
	var list map[string]string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	for _, name := range names {
		to := filepath.Join(dir, filepath.FromSlash(name))
		sum, was := list[name]
		if !was {
			if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if sum == "" {
			return fmt.Errorf("%s was not kept", name)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := copyFile(filepath.Join(p.plainDir(), sum), to, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// dropPlain lets go of content no list has used for as long as undo keeps steps.
func (p *Project) dropPlain() {
	if Limits.CheckpointDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -Limits.CheckpointDays)
	files, _ := os.ReadDir(p.plainDir())
	for _, f := range files {
		if info, err := f.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(p.plainDir(), f.Name()))
		}
	}
}

// dropStarts lets go of kept files as old as the steps undo no longer keeps.
func (p *Project) dropStarts() {
	if Limits.CheckpointDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -Limits.CheckpointDays).Format("20060102")
	refs, _ := p.shadowGit(context.Background(), nil, "for-each-ref", "--format=%(refname)", startRefs)
	for _, ref := range strings.Fields(string(refs)) {
		if day, _, _ := strings.Cut(strings.TrimPrefix(ref, startRefs), "-"); day < cutoff {
			_, _ = p.shadowGit(context.Background(), nil, "update-ref", "-d", ref)
		}
	}
}
