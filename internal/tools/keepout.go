package tools

import (
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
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
// sandbox it has or, for one that runs as the owner's own do, by itself.
func keepOut(cmd *exec.Cmd, mode SandboxMode, root string, files []string) {
	if len(files) == 0 {
		return
	}
	if mode == SandboxContainer {
		for _, file := range files {
			source := filepath.Join(root, file)
			if _, err := os.Stat(source); err == nil {
				cmd.Args = slices.Insert(cmd.Args, 2, readOnlyMount(source, path.Join("/workspace", filepath.ToSlash(file)))...)
			}
		}
		return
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
	keepOutNative(cmd, mode, resolvedPath(root), places)
}

// keptOutWords says why a command could not change a file, when that is why.
func keptOutWords(output string, free bool, files []string) string {
	if len(files) == 0 || !needsWrite.MatchString(output) {
		return ""
	}
	if !free && !slices.ContainsFunc(files, func(file string) bool { return strings.Contains(output, filepath.Base(file)) }) {
		return ""
	}
	return "A Coder is working on " + strings.Join(files, ", ") + ": until its task ends no other command changes them, outside the sandbox either. Reading them is fine. Do not try another way; if a change is needed there, tell Main or that Coder which one."
}
