package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Workspace identifies tracked and visible untracked files for command evidence.
// An empty result means the state could not be verified.
func (p *Project) Workspace(ctx context.Context) string {
	hash := sha256.New()
	var untracked string
	for _, args := range [][]string{
		{"rev-parse", "HEAD"},
		{"diff", "--no-ext-diff", "--no-textconv", "--binary", "HEAD", "--", ".", ":(exclude).mrcode", ":(exclude).mrcode/**"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Dir = p.Root
		var buf limitedBuffer
		buf.max = 4 << 20
		cmd.Stdout = &buf
		if err := cmd.Run(); err != nil {
			// No Git history here: fingerprint the files themselves, so a new
			// project can still record and verify its evidence.
			return p.filesDigest(ctx)
		}
		if buf.truncated {
			return p.fullWorkspaceDigest(ctx)
		}
		output := buf.String()
		if args[0] == "ls-files" {
			output = withoutHarness(output)
		}
		fmt.Fprintf(hash, "%d:", len(output))
		io.WriteString(hash, output)
		if args[0] == "ls-files" {
			untracked = output
		}
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return ""
	}
	defer root.Close()
	var total int64
	for _, name := range strings.Split(strings.TrimSuffix(untracked, "\x00"), "\x00") {
		if name == "" || name == ".mrcode" || strings.HasPrefix(name, ".mrcode/") {
			continue
		}
		info, err := root.Lstat(name)
		if ctx.Err() != nil {
			return ""
		}
		if err != nil || !info.Mode().IsRegular() || total+info.Size() > 8<<20 {
			return p.fullWorkspaceDigest(ctx)
		}
		file, err := root.Open(name)
		if err != nil {
			return ""
		}
		fmt.Fprintf(hash, "%d:%d:", info.Mode().Perm(), info.Size())
		n, err := io.Copy(hash, io.LimitReader(workspaceReader{ctx, file}, info.Size()+1))
		file.Close()
		if err != nil || n != info.Size() {
			return ""
		}
		total += n
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// filesDigest fingerprints the project files when Git has nothing to compare.
// It answers the same question: has anything changed since the evidence ran?
func (p *Project) filesDigest(ctx context.Context) string {
	hash := sha256.New()
	err := filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != p.Root && (isSkippedDir(d.Name()) || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.Type().IsRegular() || isSecret(path) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p.Root, path)
		fmt.Fprintf(hash, "%s:%d:%d:", rel, info.Mode().Perm(), info.Size())
		n, err := io.Copy(hash, io.LimitReader(workspaceReader{ctx, file}, info.Size()+1))
		file.Close()
		if err != nil || n != info.Size() {
			return fmt.Errorf("workspace changed while fingerprinting %s", rel)
		}
		return nil
	})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func (p *Project) fullWorkspaceDigest(ctx context.Context) string {
	digest, err := p.ScopeSnapshot(ctx, func(string) bool { return false })
	if err != nil {
		return ""
	}
	return digest
}

// withoutHarness drops .mrcode (the project SOT/harness) from an untracked-file
// list, so writing evidence never invalidates the fingerprint it is recorded against.
func withoutHarness(list string) string {
	var kept []string
	for _, name := range strings.Split(strings.TrimSuffix(list, "\x00"), "\x00") {
		if name == ".mrcode" || strings.HasPrefix(name, ".mrcode/") {
			continue
		}
		kept = append(kept, name)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\x00") + "\x00"
}

// ScopeSnapshot fingerprints tracked and visible untracked files outside the
// active task. Commands may generate ignored build output; they cannot earn
// proof after changing another task's files.
func (p *Project) ScopeSnapshot(ctx context.Context, allowed func(string) bool) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	cmd.Dir = p.Root
	list, gitErr := cmd.Output()
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	files := map[string]bool{}
	if gitErr == nil {
		for _, name := range strings.Split(withoutHarness(string(list)), "\x00") {
			if name != "" {
				files[name] = true
			}
		}
	} else {
		err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && name != "." && isSkippedDir(d.Name()) {
				return fs.SkipDir
			}
			if !d.IsDir() {
				files[name] = true
			}
			return ctx.Err()
		})
		if err != nil {
			return "", err
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		if !allowed(name) && !isSecret(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		info, err := root.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "%q:%s:%d:", name, info.Mode(), info.Size())
		switch {
		case info.Mode().IsRegular():
			file, err := root.Open(name)
			if err != nil {
				return "", err
			}
			n, err := io.Copy(hash, io.LimitReader(workspaceReader{ctx, file}, info.Size()+1))
			file.Close()
			if err != nil || n != info.Size() {
				return "", fmt.Errorf("could not verify file %s", name)
			}
		case info.Mode()&os.ModeSymlink != 0:
			target, err := root.Readlink(name)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(hash, "%q", target)
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

type workspaceReader struct {
	ctx context.Context
	io.Reader
}

func (r workspaceReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}
