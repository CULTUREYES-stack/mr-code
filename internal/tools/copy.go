package tools

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// A copy of the project is where Mr. Code tries what must never happen to the
// real one: taking a task's work away, or planting a mistake.

// linkedDirs hold what a build reads and never owns: a copy links to them.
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
				_ = os.Symlink(full, to)
				return filepath.SkipDir
			case skippedDir(d.Name()) && !ownDirs[slash]:
				return filepath.SkipDir
			}
			return os.MkdirAll(to, 0o700)
		}
		if p.Private(slash) {
			_ = os.Symlink(full, to)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(full); err == nil {
				_ = os.Symlink(target, to)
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
	if p.SandboxImage == "" {
		command = "cd " + shellQuote(dir) + "\n" + command
	}
	// Linux's sandbox leaves an empty folder where it showed the copy.
	if _, own := otherProjects(p.Root); own != "" && runtime.GOOS == "linux" {
		defer os.Remove(filepath.Join(own, "tmp", filepath.Base(dir)))
	}
	return p.RunCommand(context.WithValue(PlanCheck(ProofCommand(ctx)), copyKey{}, dir), command, 0)
}

// copyKey carries the copy a command runs in: the sandbox opens it beside the
// project, and a container gets it in the project's place.
type copyKey struct{}

func (p *Project) sandboxFolders(ctx context.Context, folders []string) (string, []string) {
	dir, _ := ctx.Value(copyKey{}).(string)
	switch {
	case dir == "":
		return p.Root, folders
	case p.SandboxImage != "":
		return dir, folders
	}
	return p.Root, append(slices.Clone(folders), dir)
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
	if !p.checkpointsOn() {
		return ""
	}
	checkpointLock.Lock()
	defer checkpointLock.Unlock()
	tree, _, err := p.snapshot(ctx)
	if err != nil {
		return ""
	}
	if _, err := p.shadowGit(ctx, nil, "update-ref", startRefs+time.Now().Format("20060102")+"-"+tree, tree); err != nil {
		return ""
	}
	return tree
}

// PutBack gives the named files in a copy the content they were kept with; a
// file that was not there then is removed.
func (p *Project) PutBack(ctx context.Context, dir, kept string, names []string) error {
	if _, err := p.shadowGit(ctx, nil, "cat-file", "-e", kept); err != nil {
		return err
	}
	for _, name := range names {
		to := filepath.Join(dir, filepath.FromSlash(name))
		listed, err := p.shadowGit(ctx, nil, "ls-tree", "--name-only", "-z", kept, "--", name)
		if err != nil {
			return err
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
		if info, err := os.Stat(to); err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, mode); err != nil {
			return err
		}
	}
	return nil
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
