package tools

import (
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

type keepOutKey struct{}

// KeepOut marks a command that runs beside others' work: until it ends it
// cannot change these files and folders of the project. It may read them.
func KeepOut(ctx context.Context, files []string) context.Context {
	return context.WithValue(ctx, keepOutKey{}, files)
}

// keptOut are the project's files this command cannot change.
func keptOut(ctx context.Context) []string {
	files, _ := ctx.Value(keepOutKey{}).([]string)
	var kept []string
	for _, file := range files {
		file = filepath.FromSlash(strings.TrimSuffix(strings.TrimSpace(file), "/"))
		if file != "" && filepath.Clean(file) != "." && filepath.IsLocal(file) {
			kept = append(kept, filepath.Clean(file))
		}
	}
	return kept
}

// keepOut closes the files to a command that is ready to start, inside the
// sandbox it has or, for one that runs as the owner's own do, by itself. It
// reports whether it could. On Linux and in a container only a file that is
// there already can be closed.
func keepOut(cmd *exec.Cmd, mode SandboxMode, root string, files []string) bool {
	if len(files) == 0 {
		return false
	}
	if mode == SandboxContainer {
		for _, file := range files {
			source := filepath.Join(root, file)
			if _, err := os.Stat(source); err == nil {
				cmd.Args = slices.Insert(cmd.Args, 2, readOnlyMount(source, path.Join("/workspace", filepath.ToSlash(file)))...)
			}
		}
		return true
	}
	var places []string
	for _, file := range files {
		// A link's own place, and the file it leads to.
		at := filepath.Join(resolvedPath(root), file)
		for _, place := range []string{at, resolvedPath(at)} {
			if !slices.Contains(places, place) {
				places = append(places, place)
			}
		}
	}
	return keepOutNative(cmd, mode, resolvedPath(root), places)
}

// namesFile says whether a line names the file, by its path or its own name,
// or a folder above it.
func namesFile(line, file string) bool {
	if strings.Contains(line, file) {
		return true
	}
	return slices.ContainsFunc(strings.FieldsFunc(line, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("'\"`:(),", r) }), func(word string) bool {
		if word = strings.TrimSuffix(word, "/"); path.Base(word) == path.Base(file) {
			return true
		}
		for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
			if word == dir || strings.HasSuffix(word, "/"+dir) {
				return true
			}
		}
		return false
	})
}

// keptOutWords says why a command could not change a file, when that is why: a
// refusal that names one of them, or a folder above it.
func keptOutWords(output string, files []string) string {
	named := false
	for line := range strings.Lines(strings.ToLower(output)) {
		named = named || needsWrite.MatchString(line) && slices.ContainsFunc(files, func(file string) bool {
			return namesFile(line, strings.ToLower(filepath.ToSlash(file)))
		})
	}
	if !named {
		return ""
	}
	return "A Coder holds " + strings.Join(files, ", ") + " until its task ends. Reading is fine.\nSomething there must change: tell Main or that Coder."
}
