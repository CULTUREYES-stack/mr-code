package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	allowed, _ := os.ReadFile(filepath.Join(m.stateDir, "keys-in-builds"))
	if !slices.Contains(strings.Split(string(allowed), "\n"), command) {
		standIns = m.project.StandIns(dir)
	}
	return dir, done, standIns, nil
}

// privateShipped says what private content ships, or could.
func (m *model) privateShipped(ctx context.Context, plan spec.Spec) ([]string, error) {
	text, _, _, _ := m.openPlan()
	b := spec.ReadBlueprint(text)
	private := m.project.PrivateFiles(b.NeverShips)
	if len(private) == 0 {
		if len(b.NeverShips) > 0 {
			m.say("The plan keeps " + strings.Join(b.NeverShips, ", ") + " out of what ships. No such file is in the project now, so there was nothing to look for.")
		}
		if b.ShipsBy == "" || len(b.Ships) == 0 {
			return nil, nil
		}
	}
	builders := m.releaseFiles(ctx, plan, b.ShipsBy)
	doubtful := func(rel string) bool { return testFile(rel) || slices.Contains(builders, rel) }
	if b.ShipsBy == "" {
		return m.project.Leaks(ctx, m.root, b.Ships, private, nil, doubtful), nil
	}
	dir, done, standIns, err := m.releaseCopy(ctx, b.ShipsBy)
	if err != nil {
		return nil, err
	}
	defer done()
	if len(private) > 0 {
		m.say("Building what ships in a copy, to look for what must stay private.")
	} else {
		m.say("Building what ships in a clean copy, the way who gets it would.")
	}
	ran, out, err := m.release(ctx, dir, b.ShipsBy)
	if err != nil {
		return nil, err
	}
	if !ran && len(standIns) > 0 {
		asked := slices.Equal(m.buildKeysTold, []string{b.ShipsBy}) && !m.headless
		if m.buildKeysNo != b.ShipsBy && len(m.letStay(ctx, []string{b.ShipsBy}, "keys-in-builds", buildKeysAction, "Mr. Code builds it a few times in a copy, to look for private things in it. What it does with your keys is real: it can change things or spend money in your accounts.\nCommand: ", &m.buildKeysTold)) == 0 {
			return m.privateShipped(ctx, plan)
		}
		if asked {
			m.buildKeysNo = b.ShipsBy
		}
		if m.buildKeysNo == b.ShipsBy {
			return []string{fmt.Sprintf("%s: `%s` works only with the owner's real keys, and the owner said no to that. Send the plan again now, with propose_plan and only the 'made by' command changed to one that builds the same thing without them, such as against a local stand-in for the service; its finished tasks stay finished:\n%s", needsRealKeys, b.ShipsBy, tail(out, 4<<10))}, nil
		}
		return []string{fmt.Sprintf(needsRealKeys+": what ships could not be built in a clean copy with `%s`, so nobody can say what is in it. The copy holds stand-ins for the owner's keys, never the real ones: when that is why it failed, send the plan again with a 'made by' command that builds without them, such as one against a local stand-in for the service; its finished tasks stay finished:\n%s", b.ShipsBy, tail(out, 4<<10))}, nil
	}
	if !ran {
		return []string{fmt.Sprintf(notDelivered+"what ships could not be built in a clean copy with `%s`, so nobody can say what is in it:\n%s", b.ShipsBy, tail(out, 4<<10))}, nil
	}
	for _, name := range b.Ships {
		if len(private) == 0 && (strings.Contains(name, " ") || filepath.IsAbs(name)) {
			// Words, or the whole project: no file to miss.
			continue
		}
		if !tools.Holds(dir, name) {
			return []string{fmt.Sprintf(notDelivered+"the plan says %s ships, and `%s` made no such file in a clean copy: send the plan again with the right Ships line or command, its finished tasks stay finished", name, b.ShipsBy)}, nil
		}
	}
	leaks := m.project.Leaks(ctx, dir, b.Ships, private, nil, doubtful)
	for standIn, files := range standIns {
		// A key that public files hold openly too is no secret of these.
		if slices.ContainsFunc(files, func(rel string) bool { return !slices.Contains(private, rel) }) {
			continue
		}
		leaks = append(leaks, naming(m.project.Leaks(ctx, dir, b.Ships, nil, []string{standIn}, nil), "the key in "+files[0])...)
	}
	if len(leaks) > 0 || len(builders) == 0 {
		return leaks, nil
	}
	return m.plantedLeaks(ctx, b, private, builders)
}

// sendsOut is a command that hands the release to the world.
var sendsOut = regexp.MustCompile(`(?i)\b(npm|pnpm|yarn|bun|cargo|twine|gem|vsce|wrangler|vercel|netlify|firebase|fly|gh|docker|aws|gcloud|az|eas|rsync|scp|semantic-release|goreleaser|poetry)\b[^\n&|;]*\b(publish|deploy|push|upload|submit|sync|release create)\b|\b(rsync|scp|semantic-release)\b`)

// scriptText is a command with the text of the package scripts it runs.
func (m *model) scriptText(command string) string {
	var pack struct{ Scripts map[string]string }
	if data, err := os.ReadFile(filepath.Join(m.root, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pack)
	}
	text := command
	for _, word := range strings.Fields(command) {
		if script := pack.Scripts[word]; script != "" {
			text += "\n" + script
		}
	}
	return text
}

// shipsFault refuses a plan whose lines on what ships cannot be checked.
func (m *model) shipsFault(body string, plan spec.Spec) error {
	b := spec.ReadBlueprint(body)
	if b.ShipsUnread != "" {
		return fmt.Errorf("the Ships line names `%s` without saying it makes what ships: write '- Ships: <folder>, made by `<command>`', and only the paths and that command on the line", b.ShipsUnread)
	}
	if runs := m.scriptText(b.ShipsBy); isIrreversible("run command", "Command: "+runs) || sendsOut.MatchString(runs) {
		return fmt.Errorf("'made by' names `%s`, which does more than build: Mr. Code runs it in a copy to look inside, so name the command that only builds what ships", b.ShipsBy)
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

func (m *model) release(ctx context.Context, dir, command string) (bool, string, error) {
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
				logEvent("keys", "cannot keep what the owner let stay", err)
			}
			*told = nil
			return nil
		}
	}
	*told = found
	return found
}
