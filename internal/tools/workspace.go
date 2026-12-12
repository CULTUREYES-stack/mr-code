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
	"strings"
	"time"
)

// Workspace identifies tracked and visible untracked files for command evidence.
// An empty result means the state could not be verified within the scan limits.
func (p *Project) Workspace(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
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
		if err := cmd.Run(); err != nil || buf.truncated {
			// No Git history here: fingerprint the files themselves, so a new
			// project can still record and verify its evidence.
			return p.filesDigest(ctx)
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
		if err != nil || !info.Mode().IsRegular() || total+info.Size() > 8<<20 || ctx.Err() != nil {
			return ""
		}
		file, err := root.Open(name)
		if err != nil {
			return ""
		}
		fmt.Fprintf(hash, "%d:%d:", info.Mode().Perm(), info.Size())
		n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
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
	var total int64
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
		if total+info.Size() > 8<<20 {
			return fmt.Errorf("workspace too large to fingerprint")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p.Root, path)
		fmt.Fprintf(hash, "%s:%d:%d:", rel, info.Mode().Perm(), info.Size())
		n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
		file.Close()
		if err != nil || n != info.Size() {
			return fmt.Errorf("workspace changed while fingerprinting %s", rel)
		}
		total += n
		return nil
	})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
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
