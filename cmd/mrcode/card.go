package main

import (
	"path/filepath"
	"strings"
)

// approvalScope names what a step may touch, in the owner's words. It is what
// the card shows as "Touches:", so an owner who does not read the detail still
// knows the boundary.
func approvalScope(action, detail string) string {
	switch normalizeTool(action) {
	case "edit file":
		if p := editPathOf(detail); p != "" {
			if dir := filepath.Dir(p); dir != "." && dir != "/" {
				return dir
			}
			return p
		}
		return "one file"
	case "run command":
		if cmd, ok := strings.CutPrefix(firstLine(detail, "Command: "), ""); ok {
			return short(cmd)
		}
		return "one command"
	case "web":
		return "one address"
	case "mcp":
		return "one connected tool"
	}
	return "nothing outside this project"
}

// isIrreversible reports whether a step cannot be taken back. Deleting is the
// clear case; a plain edit can be undone, so it is not.
func isIrreversible(action, detail string) bool {
	lower := strings.ToLower(detail)
	for _, word := range []string{"rm -rf", "rm -r", "git reset --hard", "git clean", "drop table", "truncate", "push --force", "> /dev/"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	// Deleting a file through an edit is irreversible too.
	return normalizeTool(action) == "edit file" && strings.Contains(lower, "remove the file")
}

// firstLine returns the value of a detail line that starts with prefix.
func firstLine(detail, prefix string) string {
	for _, line := range strings.Split(detail, "\n") {
		if value, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// short keeps a one-line summary readable on the card.
func short(text string) string {
	if len(text) <= 48 {
		return text
	}
	return text[:45] + "…"
}
