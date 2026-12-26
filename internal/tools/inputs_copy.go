package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// shareFile is what this system offers; a test can take it away.
var shareFile = cloneFile

// KeepInputs keeps a copy of each file in dir, under the sum of its content.
// A copy that shares the disk's own blocks takes no room; the others may take
// most bytes together.
func (p *Project) KeepInputs(ctx context.Context, dir string, files map[string]Input, most int64) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var taken int64
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := files[name]
		kept := filepath.Join(dir, file.Sum)
		if _, err := os.Stat(kept); err == nil {
			continue
		}
		from, err := filepath.EvalSymlinks(p.inputPath(name))
		if err != nil {
			return err
		}
		part := kept + "." + rand.Text()
		if shareFile(from, part) != nil {
			if taken += file.Size; taken > most {
				return fmt.Errorf("this disk cannot share it, and a full copy takes more than %d MB (data_copy_mb in /settings)", most>>20)
			}
			if err := copyWhole(ctx, from, part); err != nil {
				return err
			}
		}
		err = os.Chmod(part, 0o600)
		if err == nil {
			var sum string
			if sum, err = contentSum(ctx, part); err == nil && sum != file.Sum {
				err = errors.New(name + " changed while it was being copied")
			}
		}
		if err == nil {
			err = os.Rename(part, kept)
		}
		if err != nil {
			_ = os.Remove(part)
			return err
		}
	}
	return nil
}

// PutBackInputs makes the data on disk, now, what it was, from the copies in
// dir. Whatever it replaces or takes away is first put in aside.
func (p *Project) PutBackInputs(ctx context.Context, dir, aside string, was, now map[string]Input) error {
	var restore []string
	for _, name := range slices.Sorted(maps.Keys(was)) {
		if after, there := now[name]; there && after.Sum == was[name].Sum {
			continue
		}
		if sum, err := contentSum(ctx, filepath.Join(dir, was[name].Sum)); err != nil {
			return err
		} else if sum != was[name].Sum {
			return errors.New("the copy of " + name + " is not what you approved")
		}
		restore = append(restore, name)
	}
	for _, name := range slices.Sorted(maps.Keys(now)) {
		before, known := was[name]
		if known && before.Sum == now[name].Sum {
			continue
		}
		from, err := filepath.EvalSymlinks(p.inputPath(name))
		if err != nil {
			return err
		}
		to := filepath.Join(aside, asideName(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := copyEither(ctx, from, to); err != nil {
			return err
		}
		if sum, err := contentSum(ctx, to); err != nil {
			return err
		} else if sum != now[name].Sum {
			return errors.New(name + " changed again while it was being set aside")
		}
		if !known {
			if err := os.Remove(p.inputPath(name)); err != nil {
				return err
			}
		}
	}
	for _, name := range restore {
		// A link is replaced, never followed: what it points to stays.
		to := p.inputPath(name)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		part := filepath.Join(filepath.Dir(to), "."+filepath.Base(to)+"-"+rand.Text()+".tmp")
		err := copyEither(ctx, filepath.Join(dir, was[name].Sum), part)
		if err == nil {
			err = os.Rename(part, to)
		}
		if err != nil {
			_ = os.Remove(part)
			return err
		}
	}
	for name, file := range was {
		if rights, err := strconv.ParseUint(file.Rights, 8, 32); err != nil {
			return err
		} else if now[name].Rights != file.Rights || slices.Contains(restore, name) {
			if err := os.Chmod(p.inputPath(name), os.FileMode(rights)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Project) inputPath(name string) string {
	if full := filepath.FromSlash(name); filepath.IsAbs(full) {
		return full
	}
	return filepath.Join(p.Root, filepath.FromSlash(name))
}

// asideName keeps a file's path, also of one outside the project, below the
// folder it is put in.
func asideName(name string) string {
	full := filepath.FromSlash(name)
	if filepath.IsLocal(full) {
		return full
	}
	full = strings.TrimPrefix(full, filepath.VolumeName(full))
	return filepath.Join("outside", filepath.Clean(string(filepath.Separator)+full))
}

func copyEither(ctx context.Context, from, to string) error {
	if shareFile(from, to) == nil {
		return nil
	}
	return copyWhole(ctx, from, to)
}

func copyWhole(ctx context.Context, from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, workspaceReader{ctx, in})
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(to)
	}
	return err
}
