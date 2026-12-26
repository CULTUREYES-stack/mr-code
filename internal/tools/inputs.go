package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Input is one file of approved data as it was: its content, its rights and
// its size. Stamp changes with every write, so a file is read again only then.
type Input struct {
	Sum, Rights, Stamp string
	Size               int64
}

// Inputs reads the files that names (files, folders, patterns) stand for, in
// the project or by a full path. A file whose stamp is as in known is not read
// again.
func (p *Project) Inputs(ctx context.Context, names []string, known map[string]Input) (map[string]Input, error) {
	found := map[string]Input{}
	for _, name := range names {
		name = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))), "/")
		start := name
		if at := strings.IndexAny(name, "*?["); at >= 0 {
			start = name[:strings.LastIndex(name[:at], "/")+1]
		}
		full := filepath.FromSlash(start)
		if !filepath.IsAbs(full) {
			full = filepath.Join(p.Root, full)
		}
		real, err := filepath.EvalSymlinks(full)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel, _ := filepath.Rel(real, path)
			shown := strings.TrimSuffix(filepath.ToSlash(filepath.Join(filepath.FromSlash(start), rel)), "/")
			if d.IsDir() {
				if rel != "." && (d.Name() == ".git" || d.Name() == ".mrcode") {
					return filepath.SkipDir
				}
				return nil
			}
			if start != name && !globPath(name, shown) {
				return nil
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return fmt.Errorf("%s is a link to another folder: name that folder itself", shown)
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			now := Input{Rights: fmt.Sprintf("%04o", info.Mode().Perm()), Size: info.Size(),
				Stamp: fmt.Sprintf("%d:%d:%d", info.Size(), info.ModTime().UnixNano(), changedAt(info))}
			if was, ok := known[shown]; ok && was.Stamp == now.Stamp && was.Rights == now.Rights {
				found[shown] = was
				return nil
			}
			if now.Sum, err = contentSum(ctx, path); err != nil {
				return err
			}
			found[shown] = now
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

func contentSum(ctx context.Context, path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, workspaceReader{ctx, file}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
