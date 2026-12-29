package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// What a plan says never ships is looked for by Mr. Code at the final proof:
// he builds what ships in a copy, searches it, and when the plan makes the
// release itself, plants the mistake it must stop.

// shipPrivateAction is the owner's to answer at every permission level.
const shipPrivateAction = "Let something private ship"

// buildKeysAction is asked at every level too. Mr. Code builds what ships
// several times to look inside, and a build can act on a live account.
const buildKeysAction = "Build what ships with your real keys"

// notDelivered starts the finding on a release whoever gets it could not use.
const notDelivered = "who gets this does not get it whole: "

// needsRealKeys starts the finding on a release that did not build with
// stand-ins: the owner is asked about their keys, not about what ships.
const needsRealKeys = "the release may need a real key"

// releaseCopy is a copy to build what ships in. Its keys are stand-ins unless
// the owner let this command use the real ones; standIns says which files
// held each.
func (m *model) releaseCopy(ctx context.Context, command string) (dir string, done func(), standIns map[string][]string, err error) {
	if dir, done, err = m.project.Copy(ctx); err != nil {
		return "", nil, nil, err
	}
	allowed, _ := os.ReadFile(filepath.Join(m.stateDir, "keys-in-builds-"+m.madeFrom(ctx, command)))
	if !slices.Contains(strings.Split(string(allowed), "\n"), command) {
		if standIns, err = m.project.StandIns(dir); err != nil {
			done()
			return "", nil, nil, fmt.Errorf("a made-up key could not be put in the copy: %w", err)
		}
	}
	return dir, done, standIns, nil
}

// shipLines are a plan's lines on what ships, with full paths into the project
// as the project's own: a copy holds those, never the full ones.
func (m *model) shipLines(body string) spec.Blueprint {
	b := spec.ReadBlueprint(body)
	if m.project == nil {
		return b
	}
	for _, names := range [][]string{b.Ships, b.NeverShips} {
		for i, name := range names {
			if names[i] = filepath.ToSlash(m.project.ProjectPath(name)); names[i] == "." {
				names[i] = "**"
			}
		}
	}
	return b
}

// shipsUnknownPath keeps what the last look at what ships could not tell.
func (m *model) shipsUnknownPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "ships-unknown")
}

// shipsUnknown says what could not be told about what ships, and keeps it for
// Main and for the end.
func (m *model) shipsUnknown(planID, text string) {
	m.say(text)
	kept, _ := os.ReadFile(m.shipsUnknownPath(planID))
	if err := writeState(m.shipsUnknownPath(planID), append(kept, "- "+text+"\n"...), false); err != nil {
		logEvent("ships", "what is not known could not be kept", err)
	}
}

// privateShipped says what private content ships, or could.
func (m *model) privateShipped(ctx context.Context, plan spec.Spec) ([]string, error) {
	m.leaksWhy, m.leaksSaid = "", ""
	_ = os.Remove(m.shipsUnknownPath(plan.ID))
	text, _, _, _ := m.openPlan()
	b := m.shipLines(text)
	private := m.project.PrivateFiles(b.NeverShips)
	if len(private) == 0 {
		if len(b.NeverShips) > 0 {
			m.step("The plan keeps " + strings.Join(b.NeverShips, ", ") + " out of what ships. No such file is in the project now, so there was nothing to look for.")
		}
		if b.ShipsBy == "" || len(b.Ships) == 0 {
			return nil, nil
		}
	}
	builders := m.releaseFiles(ctx, plan, b.ShipsBy)
	doubtful := func(rel string) bool { return testFile(rel) || slices.Contains(builders, rel) }
	if b.ShipsBy == "" {
		leaks, unseen, err := m.project.Leaks(ctx, m.root, b.Ships, private, nil, doubtful)
		m.sayUnseen(plan.ID, unseen)
		return leaks, err
	}
	dir, done, standIns, err := m.releaseCopy(ctx, b.ShipsBy)
	if err != nil {
		return nil, err
	}
	defer done()
	if len(private) > 0 {
		m.step("Building what ships in a copy, to look for what must stay private.")
	} else {
		m.step("Building what ships in a clean copy, the way who gets it would.")
	}
	ran, out, err := m.release(ctx, dir, b.ShipsBy)
	if err != nil {
		return nil, err
	}
	spare := m.spareable(b, private, builders)
	if !ran && len(spare) > 0 {
		stops, _, err := m.canSpare(ctx, b, spare)
		if err != nil {
			return nil, err
		}
		if len(stops) > 0 {
			return []string{fmt.Sprintf(notDelivered+"`%s` stops because of %s, and what ships can be built and used without it. What makes the release must leave a private file out and go on:\n%s", b.ShipsBy, strings.Join(stops, ", "), m.shorten(out, 4<<10))}, nil
		}
	}
	if !ran && len(standIns) > 0 {
		asked := slices.Equal(m.buildKeysTold, []string{b.ShipsBy}) && !m.headless
		if m.buildKeysNo != b.ShipsBy && len(m.letStay(ctx, []string{b.ShipsBy}, "keys-in-builds-"+m.madeFrom(ctx, b.ShipsBy), buildKeysAction, "Built a few times in a copy, to look for private things in it. Your keys are used for real: it can change things or spend money in your accounts. Your yes holds until this command or its scripts change.\nCommand: ", &m.buildKeysTold)) == 0 {
			return m.privateShipped(ctx, plan)
		}
		if err := ctx.Err(); err != nil {
			return nil, err // Stopped before an answer: that is no "no".
		}
		if asked {
			m.buildKeysNo = b.ShipsBy
		}
		if m.buildKeysNo == b.ShipsBy {
			return []string{fmt.Sprintf("%s: `%s` needs the owner's real keys, and they said no.\nCorrect only the 'made by' command, to one that builds without them (propose_plan with changes):\n%s", needsRealKeys, b.ShipsBy, m.shorten(out, 4<<10))}, nil
		}
		return []string{fmt.Sprintf(needsRealKeys+": what ships could not be built in a clean copy with `%s`. The copy holds stand-ins, never the real keys.\nWhen that is why, correct only the 'made by' command, to one that builds without them (propose_plan with changes):\n%s", b.ShipsBy, m.shorten(out, 4<<10))}, nil
	}
	if !ran {
		return []string{fmt.Sprintf(notDelivered+"what ships could not be built in a clean copy with `%s`, so nobody can say what is in it:\n%s", b.ShipsBy, m.shorten(out, 4<<10))}, nil
	}
	for _, name := range b.Ships {
		if len(private) == 0 && (strings.Contains(name, " ") || filepath.IsAbs(name)) {
			// Words, or the whole project: no file to miss.
			continue
		}
		if !tools.Holds(dir, name) {
			return []string{fmt.Sprintf(notDelivered+"the plan says %s ships, and `%s` made no such file in a clean copy: correct only the Ships line or its command: propose_plan with changes. Its finished tasks stay finished", name, b.ShipsBy)}, nil
		}
	}
	leaks, unseen, err := m.project.Leaks(ctx, dir, b.Ships, private, nil, doubtful)
	if err != nil {
		return nil, err
	}
	m.sayUnseen(plan.ID, unseen)
	for standIn, files := range standIns {
		// A key that public files hold openly too is no secret of these.
		if slices.ContainsFunc(files, func(rel string) bool { return !slices.Contains(private, rel) }) {
			continue
		}
		keys, _, err := m.project.Leaks(ctx, dir, b.Ships, nil, []string{standIn}, nil)
		if err != nil {
			return nil, err
		}
		leaks = append(leaks, naming(keys, "the key in "+files[0])...)
	}
	slices.Sort(leaks)
	if len(leaks) > 0 {
		return m.sayWhatStaysOut(ctx, b, leaks, spare)
	}
	why, note, err := m.received(ctx, b, dir, done)
	if err != nil {
		return nil, err
	}
	if note != "" {
		m.shipsUnknown(plan.ID, note)
	}
	if why != "" {
		return []string{notDelivered + why}, nil
	}
	if b.UsedBy != "" {
		text := "With only what ships there, in a folder of its own, `" + b.UsedBy + "` ran and ended without an error. That shows only what this command tries."
		if len(private) > 0 {
			text += " Left out: " + someOf(private) + "."
		}
		m.step(text)
	}
	if len(builders) == 0 {
		return nil, nil
	}
	return m.plantedLeaks(ctx, plan.ID, b, private, builders)
}

// sayUnseen names what ships that nobody could look into.
func (m *model) sayUnseen(planID string, files []string) {
	if len(files) > 0 {
		m.shipsUnknown(planID, "Too large or not readable, so not looked into for private things: "+someOf(files)+".")
	}
}

// spareMost is how many private files are left out one at a time, each with a
// build of its own, to find the ones what ships cannot do without.
const spareMost = 8

// spareable are the private files a release could be made without: not those
// that make it.
func (m *model) spareable(b spec.Blueprint, private, builders []string) []string {
	runs := m.scriptText(b.ShipsBy)
	return slices.DeleteFunc(slices.Clone(private), func(rel string) bool {
		return slices.Contains(builders, rel) || strings.Contains(runs, rel)
	})
}

// canSpare says which of these files what ships can be built and used without,
// and what went wrong without each other one, by its name. A file in neither
// was not tried.
func (m *model) canSpare(ctx context.Context, b spec.Blueprint, files []string) ([]string, map[string]string, error) {
	needed := map[string]string{}
	if len(files) == 0 {
		return nil, needed, nil
	}
	why, err := m.without(ctx, b, files)
	if err != nil || why == "" {
		return files, needed, err
	}
	if len(files) == 1 {
		needed[files[0]] = why
		return nil, needed, nil
	}
	var spared []string
	for _, rel := range files[:min(len(files), spareMost)] {
		if why, err = m.without(ctx, b, []string{rel}); err != nil {
			return nil, nil, err
		}
		if why == "" {
			spared = append(spared, rel)
		} else {
			needed[rel] = why
		}
	}
	return spared, needed, nil
}

// without builds what ships in a copy that does not have these files and uses
// it. It returns what went wrong, or "".
func (m *model) without(ctx context.Context, b spec.Blueprint, files []string) (string, error) {
	dir, done, _, err := m.releaseCopy(ctx, b.ShipsBy)
	if err != nil {
		return "", err
	}
	defer done()
	for _, rel := range files {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	ran, out, err := m.release(ctx, dir, b.ShipsBy)
	if err != nil {
		return "", err
	}
	if !ran {
		return m.shorten(out, 2<<10), nil
	}
	for _, name := range b.Ships {
		if !tools.Holds(dir, name) {
			return "it made no " + name, nil
		}
	}
	why, _, err := m.received(ctx, b, dir, done)
	return why, err
}

// received uses what ships the way who gets it would: in a new folder with
// nothing else, once the copy it was built in is gone, and with the rights any
// other account has. why is what stops them; note is what could not be tried.
func (m *model) received(ctx context.Context, b spec.Blueprint, from string, gone func()) (why, note string, err error) {
	if b.UsedBy == "" {
		return "", "What ships was built, and not used the way who gets it would: the plan's Ships line has no 'used by' command.", nil
	}
	dir, done, locked, rights, err := m.project.Received(from, b.Ships)
	if err != nil {
		return "", "", err
	}
	defer done()
	gone()
	worked, out, err := m.release(ctx, dir, b.UsedBy)
	switch {
	case err != nil:
		return "", "", err
	case worked && len(locked) > 0:
		return "", "Only the account that builds it can read " + someOf(locked) + "; `" + b.UsedBy + "` ends without an error all the same.", nil
	case worked && !rights:
		return "", "Whether another account could read what ships cannot be tried on this computer.", nil
	case worked:
		return "", "", nil
	}
	if len(locked) > 0 {
		tools.Unlock(dir)
		again, _, err := m.release(ctx, dir, b.UsedBy)
		if err != nil {
			return "", "", err
		}
		if again {
			return "only the account that builds it can read " + someOf(locked) + ", so `" + b.UsedBy + "` fails for anyone else. Give the files that ship the rights others need where they are made", "", nil
		}
	}
	return fmt.Sprintf("with only what ships there, `%s` does not work:\n%s", b.UsedBy, m.shorten(out, 4<<10)), "", nil
}

var leakedFile = regexp.MustCompile(`: the (?:text of|name of|key in) (.+)$`)

// sayWhatStaysOut notes whether what ships works without each private file found
// in it, and who uses the ones it cannot do without.
func (m *model) sayWhatStaysOut(ctx context.Context, b spec.Blueprint, leaks, spare []string) ([]string, error) {
	fileOf := func(leak string) string {
		if at := leakedFile.FindStringSubmatch(leak); at != nil && slices.Contains(spare, at[1]) {
			return at[1]
		}
		return ""
	}
	var files []string
	for _, leak := range leaks {
		if rel := fileOf(leak); rel != "" && !slices.Contains(files, rel) {
			files = append(files, rel)
		}
	}
	spared, needed, err := m.canSpare(ctx, b, files)
	if err != nil {
		return nil, err
	}
	for _, rel := range files {
		why, isNeeded := needed[rel]
		switch {
		case slices.Contains(spared, rel):
			m.leaksWhy += "Without " + rel + ", what ships still builds"
			if b.UsedBy != "" {
				m.leaksWhy += " and `" + b.UsedBy + "` ends without an error"
			}
			m.leaksWhy += ".\n"
		case !isNeeded:
			m.leaksWhy += "Whether what ships works without " + rel + " was not tried.\n"
		default:
			m.leaksWhy += rel + " cannot be left out"
			reading, stop := context.WithTimeout(ctx, readUsesFor)
			uses, err := m.project.UsedBy(reading, []string{rel}, testFile)
			stop()
			if err == nil && len(uses.Direct) > 0 {
				m.leaksWhy += ": " + someOf(uses.Direct) + " uses it"
			}
			m.leaksWhy += ".\n"
			m.leaksSaid += "\nWithout " + rel + ": " + why
		}
	}
	return leaks, nil
}

// sendsOut is a command that hands the release to the world.
var sendsOut = regexp.MustCompile(`(?i)\b(npm|pnpm|yarn|bun|cargo|twine|gem|vsce|wrangler|vercel|netlify|firebase|fly|gh|docker|aws|gcloud|az|eas|rsync|scp|semantic-release|goreleaser|poetry)\b[^\n&|;]*[\s"'](publish|deploy|push|upload|submit|sync|release create)\b|\b(rsync|scp|semantic-release)\b`)

var gitPush = regexp.MustCompile(`(?i)\bgit(?:\s+-\S+(?:\s+[^\s-]\S*)?)*\s+push\b`)

// namedByOption is a part of the project an option names; `--features sync`
// sends nothing.
var namedByOption = regexp.MustCompile(`--(?:features|bin|example|test|bench|package|filter|target)[= ][^\s;&|]+`)

// scriptText is a command with the text of the package scripts it runs, and of
// the ones those run, before and after them too.
// shortcut: only the package.json in the project's own folder.
func (m *model) scriptText(command string) string {
	var pack struct{ Scripts map[string]string }
	if data, err := os.ReadFile(filepath.Join(m.root, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pack)
	}
	text, seen := command, map[string]bool{}
	for left := []string{command}; len(left) > 0; left = left[1:] {
		for _, word := range strings.Fields(left[0]) {
			word = strings.TrimPrefix(strings.Trim(word, `"';&|()`), "npm:")
			if pack.Scripts[word] == "" {
				continue
			}
			for _, name := range []string{"pre" + word, word, "post" + word} {
				if script := pack.Scripts[name]; script != "" && !seen[name] {
					seen[name] = true
					text += "\n" + script
					left = append(left, script)
				}
			}
		}
	}
	return text
}

// shipsFault refuses a plan whose lines on what ships cannot be checked.
func (m *model) shipsFault(body string, plan spec.Spec) error {
	b := m.shipLines(body)
	if b.ShipsUnread != "" {
		return fmt.Errorf("the Ships line names `%s` without saying it makes what ships: write '- Ships: <folder>, made by `<command>`', and only the paths and that command on the line", b.ShipsUnread)
	}
	for _, command := range []string{b.ShipsBy, b.UsedBy} {
		if rule, found := m.checkRule("run command", "Working directory: "+m.root+"\nCommand: "+command); command != "" && found && rule == "deny" {
			return fmt.Errorf("the owner's rules never allow `%s`, which the Ships line names", command)
		}
	}
	if runs := m.scriptText(b.ShipsBy); isIrreversible("run command", "Command: "+runs) || sends(runs) {
		return fmt.Errorf("'made by' names `%s`, which does more than build: Mr. Code runs it in a copy to look inside, so name the command that only builds what ships", b.ShipsBy)
	}
	if runs := m.scriptText(b.UsedBy); isIrreversible("run command", "Command: "+runs) || sends(runs) {
		return fmt.Errorf("'used by' names `%s`, which does more than use it: Mr. Code runs it in a folder of its own, so name a command that only uses what ships", b.UsedBy)
	}
	if b.ShipsBy != "" && len(b.Ships) > 0 && !slices.ContainsFunc(b.Ships, func(name string) bool {
		name, _, _ = strings.Cut(strings.TrimPrefix(name, "./"), "*")
		return strings.Contains(b.UsedBy, strings.TrimSuffix(name, "/")) && b.UsedBy != ""
	}) {
		return noted{fmt.Errorf("the Ships line does not say how who gets it uses it: end it with ', used by `<command>`', one that uses %s in a folder that has nothing else, ends by itself, and fails when it does not work", strings.Join(b.Ships, ", "))}
	}
	if m.launch || m.project == nil {
		return nil
	}
	for _, name := range b.NeverShips {
		planned := slices.ContainsFunc(plan.Tasks, func(t spec.Task) bool {
			return slices.ContainsFunc(t.Touches, func(p string) bool { return tools.NamedBy([]string{name}, p) || tools.NamedBy([]string{p}, name) })
		})
		if !planned && !m.project.Private(name) && !(strings.ContainsAny(name, "./*") && !strings.Contains(name, " ") && strings.Count(body, name) > 1) && !slices.ContainsFunc(m.project.PrivateFiles([]string{name}), func(rel string) bool { return tools.NamedBy([]string{name}, rel) }) {
			return fmt.Errorf("'Never ships' names %q, and no file of the project or of this plan is there: write project paths, folders or patterns, separated by commas", name)
		}
	}
	return nil
}

// madeFrom names a build by its command and the scripts it runs.
func (m *model) madeFrom(ctx context.Context, command string) string {
	sum := sha256.New()
	made, _ := os.ReadFile(filepath.Join(m.root, "Makefile"))
	runs := m.scriptText(command) + "\n" + string(made)
	_, _ = io.WriteString(sum, runs)
	files, _ := m.project.Files(ctx)
	for _, rel := range files {
		if strings.Contains(runs, rel) {
			data, _ := os.ReadFile(filepath.Join(m.root, rel))
			_, _ = sum.Write(append([]byte("\n"+rel+"\n"), data...))
		}
	}
	return hex.EncodeToString(sum.Sum(nil))[:12]
}

func (m *model) release(ctx context.Context, dir, command string) (bool, string, error) {
	// A rule set after the plan was approved holds too.
	if rule, found := m.checkRule("run command", "Working directory: "+m.root+"\nCommand: "+command); found && rule == "deny" {
		return false, "The owner's rules never allow this command.", nil
	}
	result, err := m.project.RunInCopy(ctx, dir, command)
	if result.Execution != nil {
		// It ran: a failing release is an answer, not an error.
		err = ctx.Err()
	}
	return result.Execution != nil && result.Execution.Status == "passed", m.project.Hide(result.Content), err
}

// releaseFiles are the plan's own files that the release command runs.
func (m *model) releaseFiles(ctx context.Context, plan spec.Spec, command string) []string {
	files, err := m.project.Files(ctx)
	if err != nil || command == "" {
		return nil
	}
	made, _ := os.ReadFile(filepath.Join(m.root, "Makefile"))
	runs := m.scriptText(command) + "\n" + string(made)
	return slices.DeleteFunc(files, func(rel string) bool {
		return rel == "package.json" || rel == "Makefile" || !strings.Contains(runs, rel) ||
			!slices.ContainsFunc(plan.Tasks, func(t spec.Task) bool { return t.AllowsPath(rel) })
	})
}

// letStay leaves out what the owner said may stay. What is found goes back to
// the model to mend first; found again, the owner is asked.
func (m *model) letStay(ctx context.Context, found []string, keptIn, action, label string, told *[]string) []string {
	kept := filepath.Join(m.stateDir, keptIn)
	data, _ := os.ReadFile(kept)
	left := strings.Split(string(data), "\n")
	found = slices.DeleteFunc(found, func(one string) bool { return slices.Contains(left, one) })
	if len(found) == 0 {
		*told = nil
		return nil
	}
	if !m.headless && m.project.ApproveCommand != nil && slices.Equal(found, *told) {
		if ok, err := m.project.ApproveCommand(ctx, action, label+strings.Join(found, ", ")); err == nil && ok {
			if err := writeState(kept, []byte(strings.Join(append(left, found...), "\n")), false); err != nil {
				logEvent(keptIn, "cannot keep what the owner let stay", err)
			}
			*told = nil
			return nil
		}
	}
	*told = found
	return found
}
