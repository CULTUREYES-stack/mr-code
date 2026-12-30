package main

import (
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// approvalScope names what a step may touch, in the owner's words. It is what
// the card shows as "Touches:", so an owner who does not read the detail still
// knows the boundary.
func approvalScope(action, detail string) string {
	switch normalizeTool(action) {
	case "edit file":
		if p := editPathOf(detail); p != "" {
			if dir := path.Dir(filepath.ToSlash(p)); dir != "." && dir != "/" {
				return dir
			}
			return p
		}
		return "one file"
	case "run command":
		if cmd := firstLine(detail, "Command: "); cmd != "" {
			return short(cmd)
		}
		return "one command"
	case "web":
		if strings.HasPrefix(detail, "Search: ") {
			return "nothing, it only searches"
		}
		return "one address"
	case "create folder":
		return "that new folder only"
	case "open project":
		return "no files; only where this chat works"
	case normalizeTool(tools.LookAction):
		return "the app only, in a private browser, never your screen"
	case useSite:
		return "that website, in Mr. Code's own browser window"
	case ownerBrowser:
		return "that website, with your own sign-ins"
	case addExtension:
		return "your browser: one extension, added by you"
	case wholeComputer:
		return "any app on your screen"
	case outsideSandbox:
		return "anything your account can"
	case normalizeTool(otherChatsAction):
		return "nothing, it reads your other projects' chats"
	case normalizeTool(generalRuleAction):
		return "every project, from now on"
	case "install plugin":
		return "Mr. Code itself, in every project"
	case normalizeTool(buildKeysAction):
		return "your accounts, with your real keys"
	case normalizeTool(shipPrivateAction):
		return "everyone who gets what you ship"
	case normalizeTool(changedDataAction), normalizeTool(putDataBackAction):
		return "what this work reads and gives"
	case normalizeTool(strayKeyAction):
		return "everyone who gets this project or its build"
	case "read folder":
		return "nothing, it only reads"
	case "mcp":
		return "one connected tool"
	}
	return "nothing outside this project"
}

// takesAway finds what takes something away for good anywhere in a step, also
// inside a quoted script; harmlessDevice is output thrown away or shown.
var (
	takesAway      = regexp.MustCompile(`(?i)(?:^|[^\w-])(?:rm -r|git reset --hard|git clean|drop table|truncate\b|git push|git branch -d|git tag -d|git stash (?:drop|clear))|push --force|>\s*/dev/`)
	harmlessDevice = regexp.MustCompile(`(?:[0-9&]?>>?)\s*/dev/(?:null|stdout|stderr|tty)\b`)
)

// isIrreversible reports whether a step cannot be taken back. Deleting is the
// clear case; a plain edit can be undone, so it is not.
func isIrreversible(action, detail string) bool {
	if outsideFolder(detail) != "" || normalizeTool(action) == outsideSandbox || action == buildKeysAction || action == shipPrivateAction || strings.Contains(detail, "\n"+tools.UncoveredEdit) {
		// Undo covers the open project only.
		return true
	}
	if normalizeTool(action) == "edit file" {
		// The words below are commands; in a file they are only text.
		return false
	}
	if normalizeTool(action) != "web" && takesAway.MatchString(harmlessDevice.ReplaceAllString(detail, "")) {
		return true
	}
	// A command that deletes files: rm, rmdir, unlink, or find -delete.
	if normalizeTool(action) == "run command" {
		typed := detail
		for _, label := range []string{"Command: ", "command: "} {
			if _, after, ok := strings.Cut(detail, label); ok {
				typed = after
				break
			}
		}
		cmd := strings.ToLower(typed)
		// Code fetched and run at once (curl … | sh) cannot be taken back.
		if pipesIntoShell(cmd) {
			return true
		}
		parts, _ := scanCommand(cmd)
		typedParts, _ := scanCommand(typed)
		for i, part := range parts {
			words := strings.Fields(bareCommand(part))
			if len(words) == 0 {
				continue
			}
			args := " " + strings.Join(words[1:], " ") + " "
			switch strings.TrimSuffix(filepath.Base(words[0]), ".exe") {
			case "rm", "rmdir", "unlink", "shred", "dd",
				// PowerShell and Windows' own shell.
				"remove-item", "ri", "del", "erase", "rd", "clear-recyclebin", "format-volume", "clear-disk", "remove-partition":
				return true
			case "sh", "bash", "zsh", "dash", "ksh":
				for j, word := range words[1:] {
					if !strings.HasPrefix(word, "-") {
						break
					}
					if strings.HasSuffix(word, "c") && !strings.HasPrefix(word, "--") {
						if inner := strings.Trim(strings.Join(words[j+2:], " "), `"'`); inner != "" && isIrreversible(action, "Command: "+inner) {
							return true
						}
						break
					}
				}
			case "cmd", "powershell", "pwsh":
				// What Windows' shells are given to run is judged the same way.
				for j, word := range words[1:] {
					switch word {
					case "/c", "/k", "-c", "-command":
						inner := strings.Trim(strings.Join(words[j+2:], " "), `"'`)
						if inner != "" && isIrreversible(action, "Command: "+inner) {
							return true
						}
					}
				}
			case "move-item", "mi", "move":
				// As with mv, a move can replace a file without a copy.
				return true
			case "xargs":
				for _, word := range words[1:] {
					switch filepath.Base(word) {
					case "rm", "rmdir", "unlink", "shred":
						return true
					}
				}
			case "mv":
				// A move can replace a file without a copy.
				if !strings.Contains(args, " -n ") && !strings.Contains(args, " --no-clobber ") {
					return true
				}
			case "find":
				for _, run := range runsOf(part, 0)[1:] {
					if isIrreversible(action, "Command: "+run) {
						return true
					}
				}
			case "rsync":
				if strings.Contains(args, " --delete") || strings.Contains(args, " --remove-source-files ") {
					return true
				}
			case "curl", "wget":
				// Lower case here: -X DELETE, -XDELETE, --request=DELETE, --method=DELETE.
				if curlDeletes.MatchString(args) {
					return true
				}
			case "aws", "gcloud", "az", "gsutil", "supabase", "stripe":
				if cloudDeletes.MatchString(args) {
					return true
				}
			case "vercel", "netlify", "wrangler", "firebase", "fly", "flyctl", "heroku", "eas", "railway", "serverless", "sls", "cdk", "pulumi", "surge":
				if len(words) == 1 || releases.MatchString(args) {
					return true
				}
			case "python", "python3", "node", "ruby", "perl", "deno", "bun", "php":
				if codeDeletes.MatchString(cmd) {
					return true
				}
			case "git":
				if gitIrreversible(words[1:]) || i < len(typedParts) && checkoutOverFile(firstLine(detail, "Working directory: "), strings.Fields(bareCommand(typedParts[i]))) {
					return true
				}
			case "npm", "pnpm", "yarn", "cargo", "gem", "twine", "poetry", "flit":
				if strings.Contains(args, " publish ") || strings.Contains(args, " upload ") || strings.Contains(args, " unpublish ") {
					return true
				}
			case "gh":
				if ghChanges.MatchString(args) {
					return true
				}
			case "terraform", "kubectl", "helm":
				if strings.Contains(args, " delete ") || strings.Contains(args, " destroy ") || strings.Contains(args, " apply ") || strings.Contains(args, " uninstall ") {
					return true
				}
			case "docker", "podman":
				if strings.Contains(args, " rm ") || strings.Contains(args, " rmi ") || strings.Contains(args, " prune ") || strings.Contains(args, " push ") {
					return true
				}
			}
		}
	}
	return false
}

// What reaches or removes something outside the project's undo, by tool. The
// text is in lower case.
var (
	curlDeletes  = regexp.MustCompile(`(-x\s*|--request[= ]|--method[= ])["']?delete\b`)
	cloudDeletes = regexp.MustCompile(` (rm|rb|delete|remove|destroy|terminate|purge|(delete|terminate|remove|purge)-[a-z-]+|--delete) `)
	releases     = regexp.MustCompile(` (deploy|publish|--prod|--production|submit|destroy|delete|remove|rm|up|promote|rollback|[a-z:]+:(destroy|delete|remove)) `)
	ghChanges    = regexp.MustCompile(` (create|delete|merge|close|reopen|edit|upload|comment|review|archive|rename|transfer|set|remove|delete-asset) |(-x|--method)[= ]*(post|put|patch|delete)\b`)
	codeDeletes  = regexp.MustCompile(`os\.(remove|unlink|rmdir|removedirs)|rmtree|\.unlink\(|\bunlink(sync)?\b|rm(dir)?sync|\bfs(\.promises)?\.rm|file\.delete|fileutils\.rm|deno\.remove`)
)

var pipedToShell = regexp.MustCompile(`(^|[^|])\|\s*(sudo\s+)?(sh|bash|zsh|dash|fish|pwsh|python3?|node|ruby|perl)\b([^;&|)]*)`)

// pipesIntoShell reports a pipe into a shell or interpreter that reads its
// program from the pipe (curl … | sh); "| python3 -m json.tool" runs a named
// program, which is not that.
func pipesIntoShell(cmd string) bool {
	for _, match := range pipedToShell.FindAllStringSubmatch(cmd, -1) {
		reads := true
		for _, word := range strings.Fields(match[4]) {
			if word == "--" {
				break // what follows goes to the program read from the pipe
			}
			if word != "-" && !strings.HasPrefix(word, "-s") && word != "-e" && word != "-x" && word != "-u" && word != "-eu" && word != "-ex" {
				reads = false
				break
			}
		}
		if reads {
			return true
		}
	}
	return false
}

// gitIrreversible reports a git command that discards work or reaches a
// remote, wherever its global options (-C, -c, --git-dir) put the subcommand.
func gitIrreversible(args []string) bool {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--config-env":
			args = args[1:]
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return false
	}
	rest := " " + strings.Join(args[1:], " ") + " "
	switch args[0] {
	case "push", "clean", "filter-branch", "filter-repo", "update-ref":
		return true
	case "rm":
		return !strings.Contains(rest, " --cached ")
	case "restore":
		// --staged alone only unstages; the files keep their changes.
		return !strings.Contains(rest, " --staged ") && !strings.Contains(rest, " -S ") || strings.Contains(rest, " --worktree ") || strings.Contains(rest, " -W ")
	case "reset":
		return strings.Contains(rest, " --hard ") || strings.Contains(rest, " --merge ") || strings.Contains(rest, " --keep ")
	case "checkout", "switch":
		return strings.Contains(rest, " -- ") || strings.Contains(rest, " . ") || strings.Contains(rest, " -f ") || strings.Contains(rest, " --force ") || strings.Contains(rest, " --discard-changes ")
	case "branch", "tag":
		return strings.Contains(rest, " -d ") || strings.Contains(rest, " -D ") || strings.Contains(rest, " --delete ")
	case "stash":
		return strings.Contains(rest, " drop ") || strings.Contains(rest, " clear ")
	}
	return false
}

// checkoutOverFile reports a git checkout that names a file, so git's copy
// replaces the one on disk; moving to a branch or starting one does not.
func checkoutOverFile(dir string, words []string) bool {
	at := slices.Index(words, "checkout")
	if at < 0 {
		return false
	}
	var named []string
	for _, word := range words[at+1:] {
		switch word {
		case "-b", "-B", "--orphan":
			return false
		}
		if !strings.HasPrefix(word, "-") {
			named = append(named, strings.Trim(word, `"'`))
		}
	}
	if len(named) > 1 {
		return true
	}
	if len(named) == 0 {
		return false
	}
	if c := slices.Index(words, "-C"); c >= 0 && c+1 < at {
		if other := strings.Trim(words[c+1], `"'`); filepath.IsAbs(other) {
			dir = other
		} else {
			dir = filepath.Join(dir, other)
		}
	}
	_, err := os.Stat(filepath.Join(dir, named[0]))
	return err == nil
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
	return strings.ToValidUTF8(text[:45], "") + "…"
}
