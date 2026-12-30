package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Shapes of keys beside the ones in foundKey, and the settings an
// environment file holds, where a password may be words or have symbols.
var (
	moreKeys = regexp.MustCompile(`\bSG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}|\b[0-9]{8,10}:[A-Za-z0-9_\-]{33,}|\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{16,}` +
		`|\b(?:sbp_[A-Za-z0-9]{30,}|rqsty-[A-Za-z0-9_\-+/=]{20,}|gsk_[A-Za-z0-9]{30,}|tgp_v1_[A-Za-z0-9_\-]{20,}|xai-[A-Za-z0-9]{30,}|pplx-[A-Za-z0-9]{30,}|npm_[A-Za-z0-9]{30,}|dckr_pat_[A-Za-z0-9_\-]{20,}|shp(?:at|ss|ca)_[A-Fa-f0-9]{30,}|tskey-[A-Za-z0-9\-]{20,}|api_org_[A-Za-z0-9]{30,}|ya29\.[A-Za-z0-9_\-]{30,})`)
	bearerKey   = regexp.MustCompile(`(?i:\bbearer\s+)([A-Za-z0-9._~+/=\-]{20,})`)
	addressKey  = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s/:@"']*:([^\s/@"']{6,})@`)
	settingLine = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?([A-Z][A-Z0-9_]*)=["']?([^\s"']{8,})`)
	secretWord  = regexp.MustCompile(`SECRET|TOKEN|PASSWORD|PASSWD|PASSPHRASE|_PWD$|API_?KEY|PRIVATE|_KEY$|^KEY$`)
	// publicWord starts a setting its framework puts in the page on purpose.
	publicWord  = regexp.MustCompile(`^(NEXT_PUBLIC|VITE|EXPO_PUBLIC|REACT_APP|NUXT_PUBLIC|GATSBY|PUBLIC|VUE_APP|STORYBOOK)_|PUBLISHABLE|PUBLIC_KEY`)
	placeholder = regexp.MustCompile(`(?i)password|secret|example|placeholder|change_?me|your[_-]|xxxx|\.\.\.|^[<$({\[]|[({]`)
	notYetSet   = regexp.MustCompile(`(?i)change_?me|your[_-]|example|placeholder|xxxx`)
)

// strongValue is a value that reads as a key or a password, not as a word or
// code: letters with digits or symbols, or one long run of letters.
func strongValue(value string) bool {
	if placeholder.MatchString(value) {
		return false
	}
	letters, others := 0, 0
	for _, r := range value {
		if unicode.IsLetter(r) {
			letters++
		} else if !strings.ContainsRune("/.:_-", r) {
			others++
		}
	}
	return letters > 0 && others > 0 || letters == len(value) && letters >= 16
}

// shapedKeys are the keys a text holds that nothing but a key looks like.
func shapedKeys(text string) []string {
	var out []string
	for _, at := range foundKey.FindAllStringSubmatchIndex(text, -1) {
		if at[2] < 0 {
			out = append(out, text[at[0]:at[1]])
		}
	}
	return append(out, moreKeys.FindAllString(text, -1)...)
}

// keysIn are the keys a text holds, by their shape or by the setting they
// are given to.
func keysIn(text string) []string {
	var out []string
	add := func(value string) {
		if len(value) >= minSecret && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	for _, value := range shapedKeys(text) {
		add(value)
	}
	for _, m := range foundKey.FindAllStringSubmatch(text, -1) {
		if value := m[1]; value != "" && secretValue(value) && !notYetSet.MatchString(value) {
			add(value)
		}
	}
	for _, m := range bearerKey.FindAllStringSubmatch(text, -1) {
		if strings.ContainsAny(m[1], "0123456789") {
			add(m[1])
		}
	}
	for _, m := range addressKey.FindAllStringSubmatch(text, -1) {
		if strongValue(m[1]) {
			add(m[1])
		}
	}
	for _, m := range settingLine.FindAllStringSubmatch(text, -1) {
		if secretWord.MatchString(m[1]) && strongValue(m[2]) {
			add(m[2])
		}
	}
	return out
}

// MaskKeys takes the keys out of a text for good, for a copy that never
// needs them back.
func MaskKeys(text string) string {
	for _, key := range keysIn(text) {
		text = strings.ReplaceAll(text, key, "[hidden key]")
	}
	return text
}

// learnEnv holds the keys in the project's own environment files, so a
// command that prints one shows its name. They are not given to commands:
// the app reads its own file.
func (h *heldSecrets) learnEnv(root string) {
	if !HideFoundKeys {
		return
	}
	private, settings, open := map[string]string{}, map[string]string{}, map[string]bool{}
	for _, example := range []string{".env.example", ".env.sample", ".env.template"} {
		data, _ := os.ReadFile(filepath.Join(root, example))
		for _, m := range settingLine.FindAllStringSubmatch(string(data), -1) {
			open[m[2]] = true
		}
	}
	for _, path := range envFiles(root) {
		data, err := os.ReadFile(path)
		if err != nil || len(data) > 1<<20 {
			continue
		}
		for _, m := range settingLine.FindAllStringSubmatch(string(data), -1) {
			if name, value := m[1], m[2]; secretWord.MatchString(name) && (strongValue(value) || secretValue(value)) {
				private[name] = value
			} else if in := addressKey.FindStringSubmatch(value); in != nil && strongValue(in[1]) {
				private[name] = in[1]
			} else if !open[value] && !publicWord.MatchString(name) && !plainSetting.MatchString(name+"="+value) {
				settings[name] = value
			}
		}
	}
	h.mu.Lock()
	h.private, h.settings = private, settings
	h.mu.Unlock()
}

// plainSetting is a setting that says how the project runs, not who it is: a
// name, a mode, a number, a path, or an address with nothing after its host.
var plainSetting = regexp.MustCompile(`(?i)^(\w*_)?(NAME|ENV|MODE|LEVEL|REGION|LOCALE|TITLE|DIR|PATH|VERSION|MODEL|TZ|HOST|HOSTNAME)=|=(production|development|localhost\S*|[\d.:,]+|[./~]\S*|\w+://[^\s/@?]+/?)$`)

// everydayValue is a value made of short words, as in DB_USER=postgres, or an
// address whose path is short words too: hidden wherever it appears, it would
// garble every message that uses the same word.
var everydayValue = regexp.MustCompile(`(?i)^([a-z]{1,11}([_-][a-z]{1,11})*|\w+://[^\s/@?]+(/([a-z]{1,11}|v\d{1,3}))*/?)$`)

// takeBackKeys puts each file a command wrote a known key into back as it was
// before the command, and says which. One known by its shape alone, or that no
// copy was kept of, stays and is left for the model to mend. moved are keys the
// project's files held before the command. It is a step of its own, so /undo
// brings back what was taken.
func (p *Project) takeBackKeys(ctx context.Context, start *stepStart, since time.Time, base string) (back, moved []string) {
	p.secrets.learnEnv(p.Root)
	known := p.secrets.guarded(true)
	strays := p.strayKeys(since, base)
	keys := p.secrets.guarded(true)
	for _, stray := range strays {
		rel, name, _ := strings.Cut(stray, ": ")
		line := slices.MaxFunc(strings.Split(keys[name], "\n"), func(a, b string) int { return len(a) - len(b) })
		if _, err := p.shadowGit(ctx, []byte(line+"\n"), "grep", "-qF", "-f", "-", start.before); err == nil {
			moved = append(moved, stray)
			continue
		}
		if known[name] == "" || start.unheld[rel] || generatedPath(rel) {
			continue
		}
		_, _ = p.recordStep(ctx, "took back a key: "+rel, func() error {
			// One this step holds no copy of could never be undone: it stays.
			if unheld, err := p.unheldFiles(ctx); err != nil || unheld[rel] {
				return err
			}
			err := p.PutBack(ctx, p.Root, start.before, []string{rel})
			if err == nil {
				back = append(back, stray)
			}
			return err
		}, rel)
	}
	return back, moved
}

// guarded are the keys that belong in no file but the environment's: typed by
// the owner, kept in the project's .env, seen in a chat or in output, or of a
// shape only a key has. all adds the made-up looking ones the project's own
// files already held, such as a password in a test.
func (h *heldSecrets) guarded(all bool) map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]string{}
	if !HideFoundKeys {
		return out
	}
	public := h.public()
	for name, value := range h.values {
		if !public[value] && (all || !h.inFiles[value] || len(shapedKeys(value)) > 0) {
			out[name] = value
		}
	}
	for name, value := range h.private {
		if !public[value] {
			out[name] = value
		}
	}
	return out
}

// public are the values the project's .env gives a public name. It needs mu.
func (h *heldSecrets) public() map[string]bool {
	public := map[string]bool{}
	for name, value := range h.private {
		if publicWord.MatchString(name) {
			public[value] = true
		}
	}
	return public
}

func (h *heldSecrets) isPublic(value string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.public()[value]
}

// foundNames are the names of the keys found so far.
func (h *heldSecrets) foundNames() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return maps.Clone(h.found)
}

// sawInFiles notes the keys a read of the project's files was the first to
// show, before holds the ones known until then.
func (h *heldSecrets) sawInFiles(before map[string]bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name := range h.found {
		if !before[name] {
			if h.inFiles == nil {
				h.inFiles = map[string]bool{}
			}
			h.inFiles[h.values[name]] = true
		}
	}
}

const keepKeyAdvice = "Keep it in the project's .env with save_key (a Coder says NEEDS_MAIN), and read it from the environment. Only the owner turns this guard off, in /settings under Keys found in files."

// keyInText refuses a file's new text that holds a key the file did not
// already have.
func (h *heldSecrets) keyInText(text, had string) string {
	keys := h.guarded(true)
	for _, name := range sortedNames(keys) {
		if strings.Contains(text, keys[name]) && !strings.Contains(had, keys[name]) {
			return "Not written: it would put the key " + name + " into a file that is not for keys. " + keepKeyAdvice
		}
	}
	if HideFoundKeys {
		for _, key := range shapedKeys(text) {
			if !strings.Contains(had, key) {
				return "Not written: it holds what looks like a real key (" + key[:min(4, len(key))] + "…). " + keepKeyAdvice + " A made-up key for a test is put together from parts, so nothing takes it for a real one."
			}
		}
	}
	return ""
}

// shapedMost is the largest file searched for keys nobody has seen yet.
const shapedMost = 4 << 20

// shippedDir names the folders a build or a site is handed over in.
var shippedDir = regexp.MustCompile(`(^|/)(dist|build|out|public|static|release|releases|target|\.next|\.nuxt|\.output|\.svelte-kit|www|_site)/`)

// StrayKeys are the files that hold a guarded key and are not environment
// files, as "file: KEY". since narrows it to files changed from then on; the
// zero time reads all of them, what a build wrote included.
func (p *Project) StrayKeys(since time.Time) []string { return p.strayKeys(since, "HEAD") }

// lastCommit names the last commit, or none.
func (p *Project) lastCommit() string {
	return cmp.Or(strings.TrimSpace(p.gitText("rev-parse", "--verify", "-q", "HEAD")), "none")
}

// strayKeys leaves out what the commit base already held.
func (p *Project) strayKeys(since time.Time, base string) []string {
	p.secrets.learnEnv(p.Root)
	keys, known := p.secrets.guarded(true), p.secrets.guarded(false)
	fresh := !since.IsZero() && HideFoundKeys // a key nobody has seen yet counts too
	if len(keys) == 0 && !fresh || p.Launch {
		return nil
	}
	var out []string
	// After each command only a quick look, so a big project does not wait.
	deadline := time.Now().Add(time.Second)
	_ = filepath.WalkDir(p.Root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !since.IsZero() && time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".hg", ".svn", ".mrcode", "node_modules", "bower_components", ".venv", "venv", "__pycache__", "Pods", ".gradle", ".terraform":
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(p.Root, full)
		if !d.Type().IsRegular() || isSecret(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 64<<20 || !since.IsZero() && info.ModTime().Before(since) {
			return nil
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if fresh && len(data) <= shapedMost && !bytes.ContainsRune(data, 0) {
			if shaped := shapedKeys(string(data)); len(shaped) > 0 {
				p.secrets.hide(strings.Join(shaped, "\n")) // gives each its name
				keys, known = p.secrets.guarded(true), p.secrets.guarded(false)
			}
		}
		here := known
		if shippedDir.MatchString(rel) {
			here = keys
		}
		for _, name := range sortedNames(here) {
			// One that commit already had there is not this work's.
			if bytes.Contains(data, []byte(keys[name])) && !strings.Contains(p.gitText("show", base+":./"+rel), keys[name]) {
				out = append(out, rel+": "+name)
			}
		}
		return nil
	})
	return out
}

func sortedNames[V any](m map[string]V) []string {
	var names []string
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

var (
	gitAdds = regexp.MustCompile(`\bgit\b[^;&|\n]*\badd\b`)
	// forcedAdds take in what .gitignore leaves out.
	forcedAdds  = regexp.MustCompile(`\bgit\b[^;&|\n]*\badd\b[^;&|\n]*\s(?:-[A-Za-z]*f[A-Za-z]*|--force)(?:[\s;&|]|$)`)
	quotedWords = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	shellWords  = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|[^\s"';&|])+|[;&|\n]`)
	allFlag     = regexp.MustCompile(`^-[^-mFCctuS]*a|^--all$`)
	takesValue  = regexp.MustCompile(`^-[^-mFCct]*[mFCct]$|^--(message|file|author|date|cleanup|trailer|template|fixup|squash|reuse-message|reedit-message)$`)
)

// committedToo is what a commit takes in besides what is staged: every changed
// file, or the ones it names.
func committedToo(command string) (all bool, named []string) {
	inCommit, value := false, false
	for _, word := range shellWords.FindAllString(command, -1) {
		switch {
		case strings.ContainsAny(word, ";&|\n") && len(word) == 1:
			inCommit, value = false, false
		case value:
			value = false
		case !inCommit:
			inCommit = word == "commit"
		case takesValue.MatchString(word):
			all = all || allFlag.MatchString(word)
			value = true
		case strings.HasPrefix(word, "-"):
			all = all || allFlag.MatchString(word)
		default:
			named = append(named, strings.Trim(word, `"'`))
		}
	}
	return all, named
}

// addedToo is what the git adds of a command take in: the files they name, or
// all, unless every word is a plain path from the project's own folder.
func addedToo(command string) (all bool, named []string) {
	inGit, inAdd := false, false
	for _, word := range shellWords.FindAllString(command, -1) {
		plain := filepath.ToSlash(strings.Trim(word, `"'`))
		switch {
		case strings.ContainsAny(word, ";&|\n") && len(word) == 1:
			inGit, inAdd = false, false
		case word == "cd" || word == "pushd" || word == "Set-Location" || inGit && !inAdd && (word == "-C" || strings.HasPrefix(word, "--work-tree")):
			return true, nil
		case !inAdd:
			inAdd = inGit && word == "add"
			inGit = inGit || word == "git"
		case word == "--" || word == "-f" || word == "--force":
		case strings.HasPrefix(plain, "-") || strings.ContainsAny(plain, "$`*?[]{}()<>~\\:'\"") || path.Clean(plain) == ".":
			return true, nil
		default:
			named = append(named, plain)
		}
	}
	return len(named) == 0, named
}

var commits = regexp.MustCompile(`\bgit\b[^;&|\n]*\bcommit\b`)

func (p *Project) gitText(args ...string) string {
	cmd := exec.Command("git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = p.Root
	out, _ := cmd.Output()
	return string(out)
}

// committed is a file as the last commit has it, empty when it does not.
func (p *Project) committed(rel string) string {
	return p.gitText("show", "HEAD:./"+rel)
}

// commitRefusal stops a commit that would take in a new environment file or a
// guarded key: what is committed stays in the history.
func (p *Project) commitRefusal(command string) string {
	if !HideFoundKeys || !commits.MatchString(command) {
		return ""
	}
	list := func(args ...string) []string {
		return strings.FieldsFunc(p.gitText(append([]string{args[0], "-z"}, args[1:]...)...), func(r rune) bool { return r == 0 })
	}
	unquoted := quotedWords.ReplaceAllString(command, "''")
	adds := gitAdds.MatchString(unquoted)
	all, named := committedToo(command)
	addsAll, news := addedToo(command)
	all = all || adds && addsAll
	if adds && !addsAll {
		named = append(named, news...)
	}
	added := list("diff", "--cached", "--name-only", "--relative", "--diff-filter=A")
	// What each file gains, as staged and as the command would stage it.
	gains := map[string]string{}
	read := func(diff string) {
		file := ""
		for _, line := range strings.Split(diff, "\n") {
			if name, ok := strings.CutPrefix(line, "+++ "); ok {
				file = strings.TrimSuffix(name, "\t")
			} else if strings.HasPrefix(line, "+") {
				gains[file] += line[1:] + "\n"
			}
		}
	}
	diff := []string{"diff", "-U0", "--no-color", "--no-ext-diff", "--no-prefix", "--relative"}
	read(p.gitText(append(diff, "--cached")...))
	if all {
		read(p.gitText(diff...))
	} else if len(named) > 0 {
		read(p.gitText(append(append(diff, "--"), named...)...))
	}
	if adds {
		untracked := []string{"ls-files", "-o"}
		if !forcedAdds.MatchString(unquoted) {
			untracked = append(untracked, "--exclude-standard")
		}
		for _, rel := range list(append(append(untracked, "--"), news...)...) {
			data, _ := os.ReadFile(filepath.Join(p.Root, rel))
			added, gains[rel] = append(added, rel), string(data)
		}
	}
	for _, rel := range added {
		if base := strings.ToLower(filepath.Base(rel)); strings.HasPrefix(base, ".env") && isSecret(rel) {
			return "Not committed: " + rel + " holds the project's keys and would stay in git's history. Add it to .gitignore, and take it out with git rm --cached " + rel + " if it is staged."
		}
	}
	p.secrets.learnEnv(p.Root)
	keys := p.secrets.guarded(false)
	for _, rel := range sortedNames(gains) {
		if isSecret(rel) {
			// An environment file git already keeps is the owner's choice.
			continue
		}
		for _, name := range sortedNames(keys) {
			if strings.Contains(gains[rel], keys[name]) && !strings.Contains(p.committed(rel), keys[name]) {
				return "Not committed: " + rel + " holds the key " + name + ", which would stay in git's history. Take it out first. " + keepKeyAdvice
			}
		}
		for _, key := range shapedKeys(gains[rel]) {
			if !p.secrets.isPublic(key) && !strings.Contains(p.committed(rel), key) {
				return "Not committed: " + rel + " holds what looks like a real key (" + key[:min(4, len(key))] + "…), which would stay in git's history. Take it out first. " + keepKeyAdvice
			}
		}
	}
	return ""
}

// saveKeyTool keeps a key where the app reads it and git does not.
func (p *Project) saveKeyTool() agent.Tool {
	return tool("save_key", "Keep a key in the project's .env, which git leaves out. A key is stored no other way.\n- key: the name you know it by, such as STRIPE_SECRET_KEY or FOUND_KEY_0A1B2C3D4E5F.\n- name: the variable the app reads.", map[string]any{
		"key":  map[string]any{"type": "string", "description": "The name the key is known by here, never its value"},
		"name": map[string]any{"type": "string", "description": "The environment variable the app reads, such as STRIPE_SECRET_KEY"},
	}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var a struct{ Key, Name string }
		if err := json.Unmarshal(raw, &a); err != nil {
			return agent.ToolResult{}, err
		}
		refuse := func(text string) (agent.ToolResult, error) {
			return agent.ToolResult{Content: text, IsError: true}, nil
		}
		if p.Launch {
			return refuse(ErrNoProject.Error())
		}
		if !secretName.MatchString(a.Name) {
			return refuse("name is an environment variable in capitals, such as STRIPE_SECRET_KEY")
		}
		p.secrets.mu.Lock()
		value, held := p.secrets.values[strings.Trim(a.Key, "[]$ ")]
		p.secrets.mu.Unlock()
		if !held {
			return refuse("No key is known here by that name. Ask the owner for it with ask_secret.")
		}
		if strings.ContainsAny(value, "\n\r'") {
			return refuse("This key does not fit on one line of a .env file. Tell the owner where the app reads it from, so they can put it there.")
		}
		path := filepath.Join(p.Root, ".env")
		info, err := os.Lstat(path)
		if err == nil && !info.Mode().IsRegular() || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return refuse(".env is not an ordinary file here; the owner puts the key there themselves.")
		}
		git := func(args ...string) error {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = p.Root
			return cmd.Run()
		}
		inGit := git("rev-parse", "--git-dir") == nil
		if inGit && git("ls-files", "--error-unmatch", ".env") == nil {
			return refuse("Not saved: git keeps .env in this project, so the key would be committed. Take it out first: git rm --cached .env.")
		}
		before, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return agent.ToolResult{}, err
		}
		line := a.Name + "=" + value
		if strings.ContainsAny(value, " #$\"\\`") {
			line = a.Name + "='" + value + "'"
		}
		setting := regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?` + a.Name + `=.*$`)
		after, said := string(before), "adds "+a.Name
		if setting.MatchString(after) {
			after, said = setting.ReplaceAllLiteralString(after, line), "replaces "+a.Name+"\n"+UncoveredEdit
		} else {
			if after != "" && !strings.HasSuffix(after, "\n") {
				after += "\n"
			}
			after += line + "\n"
		}
		if p.ApproveCommand == nil {
			return agent.ToolResult{}, errors.New("writes disabled: no owner approval handler configured")
		}
		leaveOut := inGit && git("check-ignore", "-q", ".env") != nil
		if leaveOut {
			said += "\nAlso adds .env to .gitignore, so git leaves it out"
		}
		if ok, err := p.ApproveCommand(ctx, "Edit file", "Path: .env\n"+said); err != nil {
			return agent.ToolResult{}, err
		} else if !ok {
			return refuse(p.Denied("file write"))
		}
		if leaveOut {
			ignore, err := os.OpenFile(filepath.Join(p.Root, ".gitignore"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0644)
			if err != nil {
				return agent.ToolResult{}, err
			}
			text := ".env\n"
			if had, _ := os.ReadFile(filepath.Join(p.Root, ".gitignore")); len(had) > 0 && had[len(had)-1] != '\n' {
				text = "\n" + text
			}
			_, err = ignore.WriteString(text)
			if closeErr := ignore.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
		}
		// Written beside it and moved in, so a full disk never empties it.
		temp, err := os.CreateTemp(p.Root, ".env.tmp-*")
		if err != nil {
			return agent.ToolResult{}, err
		}
		defer os.Remove(temp.Name())
		_, err = temp.WriteString(after)
		if closeErr := temp.Close(); err == nil {
			err = closeErr
		}
		if err == nil && info != nil {
			err = os.Chmod(temp.Name(), info.Mode().Perm())
		}
		if err == nil {
			err = os.Rename(temp.Name(), path)
		}
		if err != nil {
			return agent.ToolResult{}, err
		}
		p.secrets.learnEnv(p.Root)
		return agent.ToolResult{Content: fmt.Sprintf("Saved as %s in .env, which git leaves out. The app reads it from its environment; the code names %s, never the key.", a.Name, a.Name)}, nil
	})
}

// HideFrom is a provider that shows a model each key by its name only,
// whatever brought it into the conversation: the one gate every model of the
// team is reached through.
func (p *Project) HideFrom(inner provider.Provider) provider.Provider {
	if p == nil || inner == nil {
		return inner
	}
	return &hidingProvider{inner: inner, p: p}
}

type hidingProvider struct {
	inner provider.Provider
	p     *Project
}

func (h *hidingProvider) Stream(ctx context.Context, request provider.Request) (provider.Stream, error) {
	messages := slices.Clone(request.Messages)
	for i := range messages {
		// What a model said itself goes back as it was; it never had a key.
		if messages[i].Role != "assistant" {
			messages[i].Content = h.p.secrets.hideKept(messages[i].Content)
		}
	}
	request.Messages = messages
	return h.inner.Stream(ctx, request)
}

// Room passes on how much a backup model takes.
func (h *hidingProvider) Room(model string, own int) (string, int) {
	if backed, ok := h.inner.(interface {
		Room(string, int) (string, int)
	}); ok {
		return backed.Room(model, own)
	}
	return model, own
}

// hideKept is hide for text that is sent again and again: each is read once
// for as long as no new key is known.
func (h *heldSecrets) hideKept(text string) string {
	h.mu.Lock()
	if h.shown == nil || h.shownAt != h.count() || len(h.shown) > 4096 {
		h.shown, h.shownAt = map[string]string{}, h.count()
	}
	was, ok := h.shown[text]
	h.mu.Unlock()
	if ok {
		return was
	}
	now := h.hide(text)
	h.mu.Lock()
	if h.shownAt == h.count() {
		h.shown[text] = now
	}
	h.mu.Unlock()
	return now
}

// count changes with every key learned or setting switched. h.mu is held.
func (h *heldSecrets) count() string {
	return fmt.Sprint(h.values, h.private, len(h.signIns), HideFoundKeys)
}
