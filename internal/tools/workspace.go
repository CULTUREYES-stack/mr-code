package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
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
		{"diff", "--no-ext-diff", "--no-textconv", "--binary", "HEAD", "--"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Dir = p.Root
		var buf limitedBuffer
		buf.max = 4 << 20
		cmd.Stdout = &buf
		if err := cmd.Run(); err != nil || buf.truncated {
			return ""
		}
		output := buf.String()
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
		if name == "" {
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
