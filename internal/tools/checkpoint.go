package tools

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Checkpoints: before and after every step that can change files (an edit, a
// command, a git step), the project's files are written to a store of
// Mr. Code's own, a separate git directory in the project's state folder.
// The project's own .git, index and stash are never touched, and a folder
// without git works the same. Undo restores the files one step changed.

type checkpointStep struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Before   string    `json:"before"`
	After    string    `json:"after"`
	Time     time.Time `json:"time"`
	Skipped  []string  `json:"skipped,omitempty"`
	Undone   bool      `json:"undone,omitempty"`
	UndoneAt time.Time `json:"undoneAt,omitempty"`
	// Modes are each changed file's permissions before and after the step; 0
	// where there was no file. Steps from older versions have none.
	Modes map[string][2]os.FileMode `json:"modes,omitempty"`
	// Unheld are the changed files that were there before the step in a form
	// the store did not hold; undo leaves them as they are.
	Unheld []string `json:"unheld,omitempty"`
	// Only limits direct edits and the reverse of a partial undo to those files.
	Only []string `json:"only,omitempty"`
	// Rest marks what is left of a step after some of its files were undone:
	// the owner still chooses among them.
	Rest bool `json:"rest,omitempty"`
	// Left marks a step the owner chose to keep, so undo goes on before it.
	Left bool `json:"left,omitempty"`
}

var checkpointLock sync.Mutex

// ErrInUse is a file another window has locked.
var ErrInUse = errors.New("another Mr. Code window is using it")

// holdHistory keeps the undo history to one step at a time, also between two
// Mr. Code windows on one project.
func (p *Project) holdHistory() (release func(), err error) {
	checkpointLock.Lock()
	if p.StateDir == "" {
		return checkpointLock.Unlock, nil
	}
	fail := func(err error) (func(), error) {
		checkpointLock.Unlock()
		return nil, fmt.Errorf("the undo history cannot be opened: %w", err)
	}
	if err := os.MkdirAll(p.StateDir, 0o700); err != nil {
		return fail(err)
	}
	file, err := os.OpenFile(filepath.Join(p.StateDir, "checkpoints.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fail(err)
	}
	for until := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err = LockFile(file.Fd()); err == nil {
			return func() { UnlockFile(file); checkpointLock.Unlock() }, nil
		}
		if time.Now().After(until) {
			_ = file.Close()
			return fail(errors.New("another Mr. Code window on this project is using it"))
		}
	}
}

func (p *Project) checkpointDir() string { return filepath.Join(p.StateDir, "checkpoints") }

// checkpointsOn reports whether steps are recorded in the store.
func (p *Project) checkpointsOn() bool {
	if p.StateDir == "" || p.Launch {
		return false
	}
	_, err := exec.LookPath("git")
	return err == nil
}

// shadowGit runs git on the store with the project as its work tree, apart
// from the owner's git settings, hooks and environment.
func (p *Project) shadowGit(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return p.shadowGitIndex(ctx, filepath.Join(p.checkpointDir(), "index"), stdin, args...)
}

// beside is shadowGit for a command that only reads, begun now; the answer is
// waited for when it is asked.
func (p *Project) beside(ctx context.Context, args ...string) func() ([]byte, error) {
	var out []byte
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, err = p.shadowGit(ctx, nil, args...)
	}()
	return func() ([]byte, error) { <-done; return out, err }
}

// shadowGitIndex is shadowGit with an index of its own.
func (p *Project) shadowGitIndex(ctx context.Context, index string, stdin []byte, args ...string) ([]byte, error) {
	store := p.checkpointDir()
	base := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.autocrlf=false", "-c", "core.excludesFile=", "-c", "gc.auto=0",
		"-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "-c", "core.safecrlf=false", "-c", "core.symlinks=true", "-c", "core.longpaths=true"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Dir = p.Root
	env := []string{"GIT_DIR=" + store, "GIT_WORK_TREE=" + p.Root, "GIT_INDEX_FILE=" + index,
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("checkpoint git %s: %w %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// snapshot writes the project's files to the store and returns their tree.
// Only files whose size or time changed since the last snapshot are read.
// Private files, generated folders and files over the size setting are not
// stored; what is too much to keep is named, with a mark that tells whether
// it changed.
func (p *Project) snapshot(ctx context.Context) (string, map[string]string, error) {
	store := p.checkpointDir()
	if _, err := os.Stat(filepath.Join(store, "HEAD")); err != nil {
		if err := os.MkdirAll(store, 0o700); err != nil {
			return "", nil, err
		}
		if _, err := p.shadowGit(ctx, nil, "init", "-q"); err != nil {
			return "", nil, err
		}
	}
	exclude := ".git\n"
	for _, name := range skippedDirs {
		exclude += name + "/\n"
	}
	// Mr. Code's own state, the store included, when it sits in the project.
	state := p.StateDir
	if resolved, err := filepath.EvalSymlinks(state); err == nil {
		state = resolved
	}
	root := p.Root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if rel, err := filepath.Rel(root, state); err == nil && filepath.IsLocal(rel) {
		exclude += "/" + filepath.ToSlash(rel) + "/\n"
	}
	if err := os.MkdirAll(filepath.Join(store, "info"), 0o700); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(store, "info", "exclude"), []byte(exclude), 0o600); err != nil {
		return "", nil, err
	}
	// Checkpoints compare and restore disk bytes, even in projects with text filters.
	attributes := filepath.Join(store, "info", "attributes")
	if _, err := os.Stat(attributes); errors.Is(err, os.ErrNotExist) {
		// Reindex once so older normalized blobs cannot be reused.
		if _, err := p.shadowGit(ctx, nil, "read-tree", "--empty"); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(attributes, []byte("* -text -crlf -eol -ident -filter -working-tree-encoding\n"), 0600); err != nil {
			return "", nil, err
		}
	} else if err != nil {
		return "", nil, err
	}
	ignores := p.beside(ctx, "ls-files", "-z", "-o", "--exclude-from="+filepath.Join(store, "info", "exclude"))
	out, err := p.shadowGit(ctx, nil, "ls-files", "-z", "-m", "-o", "-d", "--exclude-standard")
	unlisted, unread := ignores()
	if err = cmp.Or(err, unread); err != nil {
		return "", nil, err
	}
	rules := ignoreRules(p.Root)
	limit := int64(Limits.CheckpointFileMB) << 20
	var add bytes.Buffer
	skipped := map[string]string{}
	seen := map[string]bool{}
	var consider func(rel string)
	consider = func(rel string) {
		if rel == "" || seen[rel] {
			return
		}
		seen[rel] = true
		if strings.HasSuffix(rel, "/") {
			// A nested repository: its files are stored as files.
			p.nestedFiles(rel, consider)
			return
		}
		if isSecret(rel) || ignoredBy(rules, rel) || generatedPath(rel) {
			return
		}
		if info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(rel))); err == nil && limit > 0 && info.Mode().IsRegular() && info.Size() > limit {
			skipped[rel] = fmt.Sprint(info.Size(), info.ModTime().UnixNano())
			return
		}
		add.WriteString(rel)
		add.WriteByte(0)
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		consider(rel)
	}
	ignored, left := p.ignoredFiles(unlisted, seen)
	for _, rel := range ignored {
		consider(rel)
	}
	maps.Copy(skipped, left)
	// --replace: a folder may have become a file, or a file a folder.
	if add.Len() > 0 {
		args := []string{"update-index", "-z", "--add", "--remove", "--replace", "--stdin"}
		if bytes.Count(add.Bytes(), []byte{0}) > 500 {
			// Many at once, as the first time: all in one pack, not a file each.
			args = append([]string{"-c", "core.bigFileThreshold=1"}, args...)
		}
		if _, err := p.shadowGit(ctx, add.Bytes(), args...); err != nil {
			return "", nil, err
		}
	}
	// What became private since it was stored is kept no longer.
	held, err := p.shadowGit(ctx, nil, "ls-files", "-z")
	if err != nil {
		return "", nil, err
	}
	var private bytes.Buffer
	for _, rel := range strings.Split(string(held), "\x00") {
		if rel != "" && (isSecret(rel) || ignoredBy(rules, rel)) {
			private.WriteString(rel + "\x00")
		}
	}
	if private.Len() > 0 {
		if _, err := p.shadowGit(ctx, private.Bytes(), "update-index", "-z", "--force-remove", "--stdin"); err != nil {
			return "", nil, err
		}
	}
	tree, err := p.shadowGit(ctx, nil, "write-tree")
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(string(tree)), skipped, nil
}

// nestedFiles visits the files of a folder git lists as one entry.
func (p *Project) nestedFiles(dir string, visit func(rel string)) {
	_ = filepath.WalkDir(filepath.Join(p.Root, filepath.FromSlash(dir)), func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && skippedDir(d.Name()) {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			if r, err := filepath.Rel(p.Root, full); err == nil {
				visit(filepath.ToSlash(r))
			}
		}
		return nil
	})
}

// ignoredFiles are the files git ignores that a step can still lose, such as a
// local database or a config of this computer. out is git's list of them, with
// the others, which are listed.
// A file over the owner's checkpoint_file_mb is left out and named, like any
// other; so is a folder that would take a step past 500 new files or four
// such files, which is a cache or a data folder.
func (p *Project) ignoredFiles(out []byte, listed map[string]bool) (files []string, left map[string]string) {
	left = map[string]string{}
	limit := int64(Limits.CheckpointFileMB) << 20
	folders, sizes, newest := map[string][]string{}, map[string]int64{}, map[string]int64{}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || listed[rel] || strings.HasSuffix(rel, "/") || generatedPath(rel) {
			continue
		}
		info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() || isSecret(rel) {
			continue
		}
		if limit > 0 && info.Size() > limit {
			left[rel] = fmt.Sprint(info.Size(), info.ModTime().UnixNano())
			continue
		}
		folder, _, _ := strings.Cut(rel, "/")
		if folder == rel {
			folder = ""
		}
		folders[folder], sizes[folder] = append(folders[folder], rel), sizes[folder]+info.Size()
		newest[folder] = max(newest[folder], info.ModTime().UnixNano())
	}
	// The folders with the fewest files first: a cache of thousands is left
	// out, and never takes the rest with it.
	names := slices.SortedFunc(maps.Keys(folders), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(folders[a]), len(folders[b])), cmp.Compare(a, b))
	})
	var total int64
	for _, name := range names {
		if len(files)+len(folders[name]) <= 500 && (limit == 0 || total+sizes[name] <= 4*limit) {
			files, total = append(files, folders[name]...), total+sizes[name]
		} else {
			left[cmp.Or(name, "the project's top folder")+"/ (files git ignores)"] = fmt.Sprint(len(folders[name]), sizes[name], newest[name])
		}
	}
	return files, left
}

// passing names files that programs rewrite as they run.
var passing = regexp.MustCompile(`(?i)(\.(log|pid|tmp|lock|tsbuildinfo|swp)|(^|/)\.DS_Store|-(wal|shm|journal))$`)

// ignoredChanged are the files git ignores that were there before a step and
// that it changed or removed. No other list shows them.
func (p *Project) ignoredChanged(ctx context.Context, before string) []string {
	after, err := p.shadowGit(ctx, nil, "write-tree")
	if err != nil || strings.TrimSpace(string(after)) == before {
		return nil
	}
	out, err := p.shadowGit(ctx, nil, "diff-tree", "-r", "-z", "--name-only", "--diff-filter=MD", before, strings.TrimSpace(string(after)))
	if err != nil || len(out) == 0 {
		return nil
	}
	// Exit code 1 says none of them is ignored.
	hidden, _ := p.shadowGit(ctx, out, "check-ignore", "-z", "--no-index", "--stdin")
	var names []string
	for _, rel := range strings.Split(string(hidden), "\x00") {
		if rel != "" && !passing.MatchString(rel) {
			names = append(names, rel)
		}
	}
	return names
}

// unheldFiles are the files on disk the last snapshot left out, or holds only
// in an older form: private, ignored and too large ones.
func (p *Project) unheldFiles(ctx context.Context) (map[string]bool, error) {
	out, err := p.shadowGit(ctx, nil, "ls-files", "-z", "-o", "-m", "--exclude-from="+filepath.Join(p.checkpointDir(), "info", "exclude"))
	if err != nil {
		return nil, err
	}
	unheld := map[string]bool{}
	for _, rel := range strings.Split(string(out), "\x00") {
		if strings.HasSuffix(rel, "/") {
			p.nestedFiles(rel, func(file string) { unheld[file] = true })
		} else if rel != "" {
			unheld[rel] = true
		}
	}
	return unheld, nil
}

// recordStep runs a step between two snapshots and records it for undo when
// it changed files. Without git or a state folder the step just runs. When
// the files cannot be recorded first, the step does not run. lost says why a
// step that did run is not covered by undo; it is apart from the step's own
// error.
func (p *Project) recordStep(ctx context.Context, label string, run func() error, paths ...string) (runErr, lost error) {
	if !p.checkpointsOn() {
		return run(), nil
	}
	start, err := p.beginStep(ctx)
	if err != nil {
		return err, nil
	}
	runErr = run()
	return runErr, p.keepStep(context.WithoutCancel(ctx), label, start, paths...)
}

// stepStart is how the files were when a step began.
type stepStart struct {
	before string
	modes  map[string]os.FileMode
	unheld map[string]bool
	// skipped is what undo does not hold, each with its size and time.
	skipped map[string]string
	at      time.Time
}

// beginStep records the files before a step runs.
func (p *Project) beginStep(ctx context.Context) (*stepStart, error) {
	release, err := p.holdHistory()
	if err != nil {
		return nil, err
	}
	defer release()
	start := &stepStart{at: time.Now()}
	start.before, start.skipped, err = p.snapshot(ctx)
	if err == nil {
		var unread error
		var modes sync.WaitGroup
		modes.Go(func() { start.modes, unread = p.storedModes(ctx) })
		start.unheld, err = p.unheldFiles(ctx)
		modes.Wait()
		err = cmp.Or(err, unread)
	}
	if err != nil {
		return nil, fmt.Errorf("the files could not be recorded for undo first, so nothing was run: %w", err)
	}
	return start, nil
}

// changedNames are the files that differ between two stored trees.
func (p *Project) changedNames(ctx context.Context, a, b string) ([]string, error) {
	out, err := p.shadowGit(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", "--name-only", a, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(string(out), "\x00"), func(s string) bool { return s == "" }), nil
}

type notMineKey struct{}

// NotMine marks a command that runs beside others' work: the files it names
// are theirs, and undoing the command leaves them as they are.
func NotMine(ctx context.Context, theirs func(file string) bool) context.Context {
	return context.WithValue(ctx, notMineKey{}, theirs)
}

// keepLateStep records a command other steps may have run beside. Its step
// holds only the files no other step changed meanwhile, so undoing it never
// takes back another step's work.
func (p *Project) keepLateStep(ctx context.Context, label string, start *stepStart) error {
	release, err := p.holdHistory()
	if err != nil {
		return err
	}
	defer release()
	after, skipped, err := p.snapshot(ctx)
	if err != nil || after == start.before {
		return err
	}
	changed, err := p.changedNames(ctx, start.before, after)
	if err != nil {
		return err
	}
	steps, err := p.readSteps()
	if err != nil {
		return err
	}
	others := map[string]bool{}
	for _, s := range steps {
		if s.Time.After(start.at) {
			names := s.Only
			if len(names) == 0 {
				names, err = p.changedNames(ctx, s.Before, s.After)
				if err != nil {
					return err
				}
			}
			for _, name := range names {
				others[name] = true
			}
		}
	}
	if theirs, _ := ctx.Value(notMineKey{}).(func(string) bool); theirs != nil {
		for _, name := range changed {
			others[name] = others[name] || theirs(name)
		}
	}
	if !slices.ContainsFunc(changed, func(name string) bool { return others[name] }) {
		return p.saveStep(ctx, label, start.before, after, skipped, start)
	}
	var info bytes.Buffer
	for _, name := range changed {
		if others[name] {
			continue
		}
		line, err := p.shadowGit(ctx, nil, "ls-tree", "-z", start.before, "--", name)
		if err != nil {
			return err
		}
		if len(line) == 0 {
			// New since the start: undo removes it.
			line = []byte("0 " + strings.Repeat("0", len(after)) + "\t" + name + "\x00")
		}
		info.Write(line)
	}
	if info.Len() == 0 {
		return nil
	}
	index := filepath.Join(p.checkpointDir(), "index-late")
	defer os.Remove(index)
	if _, err := p.shadowGitIndex(ctx, index, nil, "read-tree", after); err != nil {
		return err
	}
	if _, err := p.shadowGitIndex(ctx, index, info.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return err
	}
	out, err := p.shadowGitIndex(ctx, index, nil, "write-tree")
	if err != nil {
		return err
	}
	return p.saveStep(ctx, label, strings.TrimSpace(string(out)), after, skipped, start)
}

// keepStep adds a step that has run to the history undo reads.
func (p *Project) keepStep(ctx context.Context, label string, start *stepStart, paths ...string) error {
	release, err := p.holdHistory()
	if err != nil {
		return err
	}
	defer release()
	after, skipped, err := p.snapshot(ctx)
	if err != nil || after == start.before && len(paths) == 0 {
		return err
	}
	return p.saveStep(ctx, label, start.before, after, skipped, start, paths...)
}

// saveStep writes a step to the history; checkpointLock is held.
func (p *Project) saveStep(ctx context.Context, label, before, after string, skipped map[string]string, start *stepStart, paths ...string) error {
	var err error
	var missed []string
	for _, name := range slices.Sorted(maps.Keys(skipped)) {
		if start.skipped[name] != skipped[name] {
			missed = append(missed, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(start.skipped)) {
		if _, still := skipped[name]; !still {
			missed = append(missed, name)
		}
	}
	step := checkpointStep{ID: strconv.FormatInt(time.Now().UnixNano(), 10), Label: label, Before: before, After: after, Time: time.Now(), Skipped: missed, Only: paths}
	if step.Modes, err = p.changedModes(ctx, before, after, start.modes); err != nil {
		return err
	}
	if len(paths) == 1 {
		if _, held := step.Modes[paths[0]]; !held || start.unheld[paths[0]] {
			// Keep a notice, never a snapshot of an excluded file.
			step.Before, step.Modes = after, nil
		}
	}
	for rel := range step.Modes {
		if start.unheld[rel] {
			step.Unheld = append(step.Unheld, rel)
		}
	}
	for _, side := range [][2]string{{"before", step.Before}, {"after", step.After}} {
		if _, err := p.shadowGit(ctx, nil, "update-ref", "refs/mrcode/"+step.ID+"/"+side[0], side[1]); err != nil {
			return err
		}
	}
	steps, err := p.readSteps()
	if err != nil {
		return err
	}
	steps, old := currentSteps(append(steps, step))
	if err := p.saveSteps(steps); err != nil {
		return err
	}
	p.dropSteps(old)
	if step.Before == step.After {
		return errUncovered
	}
	return nil
}

// undoLost is what a result says when its step ran and undo has no record.
func undoLost(err error) string {
	return "This step may have changed files, and undo could not record it: /undo does not cover it. Do not run it again for that reason. " + err.Error()
}

// storedModes are the permissions now of every file the store holds.
func (p *Project) storedModes(ctx context.Context) (map[string]os.FileMode, error) {
	out, err := p.shadowGit(ctx, nil, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	modes := map[string]os.FileMode{}
	for _, rel := range strings.Split(string(out), "\x00") {
		if mode := p.modeOf(rel); mode != 0 {
			modes[rel] = mode
		}
	}
	return modes, nil
}

// changedModes are the permissions, before and after, of the files that differ
// between two snapshots.
func (p *Project) changedModes(ctx context.Context, before, after string, had map[string]os.FileMode) (map[string][2]os.FileMode, error) {
	out, err := p.shadowGit(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", "--name-only", before, after)
	if err != nil {
		return nil, err
	}
	modes := map[string][2]os.FileMode{}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel != "" {
			modes[rel] = [2]os.FileMode{had[rel], p.modeOf(rel)}
		}
	}
	return modes, nil
}

// modeOf is a regular file's permissions, or 0.
func (p *Project) modeOf(rel string) os.FileMode {
	if rel == "" {
		return 0
	}
	info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(rel)))
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Mode().Perm()
}

func (p *Project) checkpointSteps() []checkpointStep {
	steps, _ := p.readSteps()
	return steps
}

func (p *Project) readSteps() ([]checkpointStep, error) {
	file, err := os.Open(filepath.Join(p.checkpointDir(), "steps.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var steps []checkpointStep
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	damaged := false
	for scanner.Scan() {
		var step checkpointStep
		if json.Unmarshal(scanner.Bytes(), &step) == nil {
			steps = append(steps, step)
		} else {
			damaged = true
		}
	}
	if damaged {
		// The next save leaves the damaged line out, so the file is kept aside.
		if data, err := os.ReadFile(file.Name()); err == nil {
			_ = os.WriteFile(file.Name()+".bad", data, 0o600)
		}
	}
	return steps, scanner.Err()
}

func (p *Project) saveSteps(steps []checkpointStep) error {
	var buf bytes.Buffer
	for _, step := range steps {
		data, err := json.Marshal(step)
		if err != nil {
			return err
		}
		buf.Write(append(data, '\n'))
	}
	return writeFileAtomic(filepath.Join(p.checkpointDir(), "steps.jsonl"), buf.Bytes())
}

// currentSteps parts the steps from those older than the retention setting.
func currentSteps(steps []checkpointStep) (kept, old []checkpointStep) {
	if Limits.CheckpointDays <= 0 {
		return steps, nil
	}
	cutoff := time.Now().AddDate(0, 0, -Limits.CheckpointDays)
	for _, step := range steps {
		if step.Time.Before(cutoff) {
			old = append(old, step)
		} else {
			kept = append(kept, step)
		}
	}
	return kept, old
}

// dropSteps lets git remove what only these steps kept.
func (p *Project) dropSteps(old []checkpointStep) {
	for _, step := range old {
		for _, side := range []string{"before", "after"} {
			_, _ = p.shadowGit(context.Background(), nil, "update-ref", "-d", "refs/mrcode/"+step.ID+"/"+side)
		}
	}
	if len(old) > 0 {
		p.dropStarts()
		_, _ = p.shadowGit(context.Background(), nil, "gc", "-q", "--prune=now")
	}
}

// CheckpointUsage is how many steps undo keeps and the store's size.
func (p *Project) CheckpointUsage() (int, int64) {
	var size int64
	_ = filepath.WalkDir(p.checkpointDir(), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return len(p.checkpointSteps()), size
}

// ClearCheckpoints removes the store; undo starts over from the next step.
func (p *Project) ClearCheckpoints() error {
	release, err := p.holdHistory()
	if err != nil {
		return err
	}
	defer release()
	if p.StateDir == "" {
		return nil
	}
	return os.RemoveAll(p.checkpointDir())
}

type stepFile struct {
	path               string
	expected, restored fileVersion
	// exact is set when the step recorded the file's permissions; without it
	// only the executable bit is known.
	exact bool
	note  string
	// record marks MRCODE.md: undo works on its rules and keeps Mr. Code's
	// record as it is now.
	record bool
}

// stepFiles are the files a step changed, as undo (or redo) would put them.
func (p *Project) stepFiles(ctx context.Context, step checkpointStep, redo bool) ([]stepFile, error) {
	from, to := step.After, step.Before
	if redo {
		from, to = step.Before, step.After
	}
	out, err := p.shadowGit(ctx, nil, "diff-tree", "-r", "-z", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(out), "\x00")
	var files []stepFile
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) < 5 {
			continue
		}
		rel := fields[i+1]
		if len(step.Only) > 0 && !slices.Contains(step.Only, rel) {
			continue
		}
		f := stepFile{path: rel}
		if slices.ContainsFunc(meta[:2], func(mode string) bool { return mode == "120000" || mode == "160000" }) {
			f.note = "a link or nested repository; not restored"
			files = append(files, f)
			continue
		}
		if slices.Contains(step.Unheld, rel) {
			f.note = "it was there before this step and undo had no copy of it; left as it is"
			files = append(files, f)
			continue
		}
		// Every version is read before any file is touched, so a damaged
		// store stops the step instead of reading as a missing file.
		if f.expected, err = p.blobVersion(ctx, meta[0], meta[2]); err == nil {
			f.restored, err = p.blobVersion(ctx, meta[1], meta[3])
		}
		if err != nil {
			return nil, fmt.Errorf("nothing was changed: the undo history for %s cannot be read: %w", rel, err)
		}
		if modes, ok := step.Modes[rel]; ok && (modes[0] != 0 || modes[1] != 0) {
			if redo {
				modes[0], modes[1] = modes[1], modes[0]
			}
			f.exact, f.restored.Mode, f.expected.Mode = true, modes[0], modes[1]
		} else if f.restored.Exists {
			f.restored.Mode = p.cautiousMode(rel, f.restored.Mode)
		}
		if IsRecordFile(rel) {
			f.record = true
			f.expected.Contents, f.restored.Contents = rulesOnly(f.expected.Contents), rulesOnly(f.restored.Contents)
			if f.expected.Exists == f.restored.Exists && bytes.Equal(f.expected.Contents, f.restored.Contents) {
				continue // only the record changed: nothing of the owner's to undo
			}
		}
		files = append(files, f)
	}
	return files, nil
}

// blobVersion reads one side of a change; a side the change says is absent is
// a file that did not exist.
func (p *Project) blobVersion(ctx context.Context, mode, id string) (fileVersion, error) {
	if strings.Trim(id, "0") == "" || mode == "000000" {
		return fileVersion{}, nil
	}
	data, err := p.shadowGit(ctx, nil, "cat-file", "blob", id)
	if err != nil {
		return fileVersion{}, err
	}
	perm := os.FileMode(0o644)
	if mode == "100755" {
		perm = 0o755
	}
	return fileVersion{Exists: true, Mode: perm, Contents: data}, nil
}

// cautiousMode is what to give a file whose permissions were not recorded:
// what it has now, or the owner's alone when it is gone, with the executable
// bit the history does hold.
func (p *Project) cautiousMode(rel string, stored os.FileMode) os.FileMode {
	mode := p.modeOf(rel)
	if mode == 0 {
		mode = 0o600
	}
	if stored&0o100 == 0 {
		return mode &^ 0o111
	}
	return mode | mode&0o444>>2
}

// sameFile reports whether the file on disk is what the step left.
func (p *Project) sameFile(f stepFile) bool {
	rel, want := filepath.FromSlash(f.path), f.expected
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return !want.Exists
	}
	if err != nil || !info.Mode().IsRegular() || !want.Exists {
		return false
	}
	if f.exact && info.Mode().Perm() != want.Mode || !f.exact && info.Mode().Perm()&0o100 != want.Mode&0o100 {
		return false
	}
	data, err := root.ReadFile(rel)
	if f.record {
		data = rulesOnly(data)
	}
	return err == nil && bytes.Equal(data, want.Contents)
}

// rulesOnly is the owner's part of MRCODE.md, without Mr. Code's record.
func rulesOnly(data []byte) []byte {
	rules, _ := SplitRecord(string(data))
	if rules = strings.TrimRight(rules, "\r\n"); rules == "" {
		return nil
	}
	return []byte(rules + "\n")
}

// latestStep is the step /undo (or /redo) acts on.
func latestStep(steps []checkpointStep, redo bool) int {
	at := -1
	for i, step := range steps {
		if step.Left || step.Before != "" && step.Before == step.After {
			continue
		}
		if !redo && !step.Undone {
			at = i
		}
		if redo && step.Undone && (at < 0 || step.UndoneAt.After(steps[at].UndoneAt)) {
			at = i
		}
	}
	return at
}

// rewindStep previews, or with confirm applies, undo or redo of the latest
// step. Files changed by hand since are left as they are and named.
func (p *Project) rewindStep(redo bool, confirm string, choices *[]string) (string, error) {
	release, err := p.holdHistory()
	if err != nil {
		return "", err
	}
	defer release()
	steps, err := p.readSteps()
	if err != nil {
		return "", fmt.Errorf("the undo history cannot be read: %w", err)
	}
	at := latestStep(steps, redo)
	warning := ""
	if !redo && len(steps) > 0 {
		last := steps[len(steps)-1]
		if last.Before == last.After {
			warning = last.Label + " was not covered by /undo."
			if at < 0 {
				return "", errors.New(warning)
			}
			warning += " The preview is for an earlier step.\n"
		}
	}
	if at < 0 {
		if redo {
			return "", errors.New("nothing undone to redo")
		}
		return "", errors.New("no recorded step changed files in this project")
	}
	step := steps[at]
	ctx := context.Background()
	files, err := p.stepFiles(ctx, step, redo)
	if err != nil {
		return "", err
	}
	var restore, byHand, notes []string
	var preview strings.Builder
	for _, f := range files {
		switch {
		case f.note != "":
			notes = append(notes, f.path+" ("+f.note+")")
		case !p.sameFile(f):
			byHand = append(byHand, f.path)
		default:
			restore = append(restore, f.path)
			if preview.Len() < 16<<10 {
				preview.WriteString("\n✎ " + f.path + "\n" + previewChange(ctx, f.expected, f.restored))
			}
		}
	}
	command := "/undo"
	if redo {
		command = "/redo"
	}
	// Bind confirmation to the exact eligible set, direction and history revision.
	data, err := json.Marshal([]any{step, redo, restore, warning})
	if err != nil {
		return "", err
	}
	id := fmt.Sprintf("%x", sha256.Sum256(data))
	// Shell and Git snapshots cannot distinguish the owner's concurrent saves.
	choose := !redo && (len(step.Only) == 0 || step.Rest)
	if confirm == "" {
		if choose && choices != nil {
			*choices = restore
		}
		head := fmt.Sprintf("%s · %s. Apply with %s %s", step.Label, step.Time.Format("Jan 2 15:04"), command, id)
		body := head + "\n" + warning + "Files it puts back: " + strings.Join(restore, ", ")
		if choose {
			var list strings.Builder
			list.WriteString(head + "\n" + warning + "These files changed during the step. They may include your own work. Choose which changes to undo.")
			for i, path := range restore {
				fmt.Fprintf(&list, "\n%d. %s", i+1, strconv.Quote(path))
			}
			body = list.String()
		}
		if len(restore) == 0 {
			body = head + "\n" + warning + "No file can be put back."
		}
		if len(byHand) > 0 {
			body += "\nChanged by hand since, left as they are: " + strings.Join(byHand, ", ")
		}
		if len(notes) > 0 {
			body += "\nNot covered: " + strings.Join(notes, ", ")
		}
		if len(step.Skipped) > 0 {
			body += "\nToo much to keep, so not covered (/settings checkpoint_file_mb): " + strings.Join(step.Skipped, ", ")
		}
		return body + "\n" + preview.String(), nil
	}
	token, selection, _ := strings.Cut(confirm, ".")
	if token != id {
		return "", errors.New("the latest step or its files changed; open a fresh preview")
	}
	if choose && selection == "" && len(restore) > 0 {
		return "", errors.New("choose which files to restore from /undo first")
	}
	if selection == "leave" {
		steps[at].Left = true
		if err := p.saveSteps(steps); err != nil {
			return "", err
		}
		return "Left as it is: " + step.Label + ". Undo now goes on with the step before it.", nil
	}
	if len(restore) == 0 {
		return "", errors.New("nothing can be put back; open a fresh preview")
	}
	selected := map[string]bool{}
	if selection == "" || selection == "all" {
		for _, path := range restore {
			selected[path] = true
		}
	} else {
		n, err := strconv.Atoi(selection)
		if err != nil || n < 1 || n > len(restore) {
			return "", errors.New("invalid file selection; open a fresh preview")
		}
		selected[restore[n-1]] = true
	}
	var done []string
	var stopped error
	for _, f := range files {
		if !selected[f.path] {
			continue
		}
		if !p.sameFile(f) {
			stopped = fmt.Errorf("%s changed. Open a fresh preview", f.path)
		} else if err := p.putBack(f); err != nil {
			stopped = fmt.Errorf("%s: %w", f.path, err)
		}
		if stopped != nil {
			break
		}
		done = append(done, f.path)
	}
	if len(done) == 0 {
		return "", stopped
	}
	if rest := slices.DeleteFunc(slices.Clone(restore), func(path string) bool { return slices.Contains(done, path) }); len(rest) > 0 {
		// The other files stay a step of their own, to undo or redo later.
		other := step
		other.ID, other.Only, other.Rest = strconv.FormatInt(time.Now().UnixNano(), 10), rest, true
		for _, side := range [][2]string{{"before", other.Before}, {"after", other.After}} {
			if _, err := p.shadowGit(ctx, nil, "update-ref", "refs/mrcode/"+other.ID+"/"+side[0], side[1]); err != nil {
				return "", errors.Join(stopped, fmt.Errorf("restored %s, but the undo history could not be saved: %w", strings.Join(done, ", "), err))
			}
		}
		steps = slices.Insert(steps, at, other)
		at++
	}
	steps[at].Only = done
	steps[at].Undone = !redo
	steps[at].UndoneAt = time.Now()
	if err := p.saveSteps(steps); err != nil {
		return "", errors.Join(stopped, fmt.Errorf("restored %s, but the undo history could not be saved: %w", strings.Join(done, ", "), err))
	}
	if stopped != nil {
		return "", fmt.Errorf("%w. Restored so far: %s", stopped, strings.Join(done, ", "))
	}
	verb := "Undid"
	if redo {
		verb = "Redid"
	}
	result := verb + " " + step.Label + ": " + strings.Join(done, ", ")
	if len(byHand) > 0 {
		result += ". Left as you changed them: " + strings.Join(byHand, ", ")
	}
	if len(notes) > 0 {
		result += ". Not covered: " + strings.Join(notes, ", ")
	}
	return result, nil
}

// putBack writes one file as the step found it, or removes one it created,
// never through a link out of the project.
func (p *Project) putBack(f stepFile) error {
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	rel := filepath.FromSlash(f.path)
	if f.record {
		// The rules go back; the record stays as Mr. Code keeps it now.
		data, _ := root.ReadFile(rel)
		if _, record := SplitRecord(string(data)); record != "" {
			contents := record + "\n"
			if rules := f.restored.Contents; len(rules) > 0 {
				contents = string(rules) + "\n" + contents
			}
			restored := f.restored
			restored.Contents, restored.Exists = []byte(contents), true
			if restored.Mode == 0 {
				restored.Mode = 0o644
			}
			f.restored = restored
		}
	}
	if !f.restored.Exists {
		return root.Remove(rel)
	}
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return placeFile(root, rel, f.restored, f.expected.Exists, func() error {
		if !p.sameFile(f) {
			return errors.New("it changed while it was being put back; left as it is")
		}
		return nil
	})
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeProjectFile is writeFileAtomic among the owner's files.
func writeProjectFile(path string, data []byte) error {
	// A name of its own: path.tmp may be a file of the project.
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		_ = os.Remove(file.Name())
	}
	return err
}

// oneLineLabel names a command in the undo list.
func oneLineLabel(command string) string {
	line, _, more := strings.Cut(strings.TrimSpace(command), "\n")
	if len(line) > 80 {
		line, more = strings.ToValidUTF8(line[:80], ""), true
	}
	if more {
		line += " …"
	}
	return line
}
