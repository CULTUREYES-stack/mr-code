package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// One fingerprint answers one question for every caller: has anything in the
// project changed since a check ran? It reads the project's own files (the
// list every tool shares), hashing every file's contents and permissions each
// time, so a change that keeps a file's size and time is still seen. The
// result is the same with or without Git.

// Workspace is the project fingerprint recorded with every check. An empty
// result means the state could not be read, so no proof is recorded against it.
func (p *Project) Workspace(ctx context.Context) string {
	digest, _, _ := p.WorkspaceFiles(ctx)
	return digest
}

// WorkspaceFiles is the fingerprint with the files it was made of, or why it
// could not be made.
func (p *Project) WorkspaceFiles(ctx context.Context) (string, map[string]string, error) {
	digest, sums, err := p.fingerprint(ctx)
	if err != nil {
		return "", nil, err
	}
	return digest, sums, nil
}

// FileSums returns each project file with its content hash, so two moments can
// be compared file by file.
func (p *Project) FileSums(ctx context.Context) (map[string]string, error) {
	_, sums, err := p.fingerprint(ctx)
	return sums, err
}

// ChangedFiles lists the files that differ between two FileSums results:
// edited, added or removed. Sorted. A file in a generated folder is listed
// only once git tracks it, so one that just appeared there became tracked; it
// was not written now.
func ChangedFiles(before, after map[string]string) []string {
	var changed []string
	for name, sum := range after {
		if was, listed := before[name]; was != sum && (listed || !generatedPath(name)) {
			changed = append(changed, name)
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			changed = append(changed, name)
		}
	}
	sort.Strings(changed)
	return changed
}

func (p *Project) fingerprint(ctx context.Context) (string, map[string]string, error) {
	if p.Launch {
		return "", nil, ErrNoProject
	}
	names, err := p.projectFiles(ctx, "")
	if err != nil {
		return "", nil, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	hash := sha256.New()
	sums := make(map[string]string, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if isSecret(name) {
			continue
		}
		sum, err := fileSum(ctx, root, name)
		if IsRecordFile(name) {
			sum, err = recordSum(ctx, root, name)
		}
		if err != nil {
			return "", nil, err
		}
		if sum == "" {
			continue
		}
		sums[name] = sum
		fmt.Fprintf(hash, "%q:%s\n", name, sum)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), sums, nil
}

// fileSum returns a file's fingerprint, or nothing for one that no longer
// exists or is not a file. A file that cannot be read is fingerprinted by
// size, time and mode, so it never stops the work.
func fileSum(ctx context.Context, root *os.Root, name string) (string, error) {
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	unreadable := fmt.Sprintf("unreadable:%d:%d:%o", info.Size(), info.ModTime().UnixNano(), info.Mode())
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		if err != nil {
			return unreadable, nil
		}
		return "link:" + target, nil
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	file, err := root.Open(name)
	if err != nil {
		return unreadable, nil
	}
	defer file.Close()
	h := sha256.New()
	// A file that grows meanwhile, such as a log, is taken as it was when its
	// size was read: the next look at it finds it changed.
	_, err = io.Copy(h, io.LimitReader(workspaceReader{ctx, file}, info.Size()))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return unreadable, nil
	}
	return fmt.Sprintf("%o:%x", info.Mode().Perm(), h.Sum(nil)), nil
}

// recordSum is the root MRCODE.md's sum without Mr. Code's record, so writing
// the record never changes the project's state: proof and undo stay as they were.
func recordSum(ctx context.Context, root *os.Root, name string) (string, error) {
	data, err := root.ReadFile(name)
	if err != nil {
		return fileSum(ctx, root, name)
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return fileSum(ctx, root, name)
	}
	rules, _ := SplitRecord(string(data))
	if strings.TrimSpace(rules) == "" {
		// Only the record: to the project, as if the file were not there.
		return "", nil
	}
	// The blank lines that set the record apart are the record's, not the rules'.
	return fmt.Sprintf("%o:%x", info.Mode().Perm(), sha256.Sum256([]byte(strings.TrimRight(rules, "\r\n")))), nil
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
