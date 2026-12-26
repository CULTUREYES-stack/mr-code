package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
		name, start := inputStart(name)
		real, err := filepath.EvalSymlinks(p.inputPath(start))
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
			if start != name && !globPath(name, shown) || rel != "." && slices.Contains(browserFiles, d.Name()) {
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

// browserFiles are written into a folder only because someone looked at it.
var browserFiles = []string{".DS_Store", "Thumbs.db", "desktop.ini"}

// inputStart cleans a name and gives the folder or file its reading starts at.
func inputStart(name string) (clean, start string) {
	clean = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))), "/")
	if at := strings.IndexAny(clean, "*?["); at >= 0 {
		return clean, clean[:strings.LastIndex(clean[:at], "/")+1]
	}
	return clean, clean
}

// InputPlaces is where each name really is, every link followed; one that is
// not there is left out.
func (p *Project) InputPlaces(names []string) map[string]string {
	places := map[string]string{}
	for _, name := range names {
		_, start := inputStart(name)
		if real, err := filepath.EvalSymlinks(p.inputPath(start)); err == nil {
			places[name] = real
		}
	}
	return places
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
