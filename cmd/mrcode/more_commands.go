package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

// securityBrief is /security-review's ask: the same review, for security only.
const securityBrief = `Review %s for security problems only, against %s.
- Keys, tokens or passwords in code, logs or files that are sent or committed.
- Input that reaches a shell, SQL, a file path, HTML or a template unchecked.
- Sign-in, sessions, and who may do what.
- Data that can be read by someone it does not belong to.
- Unsafe defaults, open ports, outdated or risky packages.
%sEach finding: the path and line, how it could be used, and the fix. No style, no other bugs. None found: say so.
End with what you read whole, what you only searched, and what you did not look at.`

// securityWhole is how a whole project is gone through.
const securityWhole = `- List every file first. Leave out only what others wrote (installed packages) and what is built from the rest.
- Read whole each file that takes input, keeps data, signs people in, runs commands, uses the network or is published. Search all the others for each kind above.
`

// handleSecurityReview reviews the current changes, or with "all" the whole project.
func (m *model) handleSecurityReview(of string) (*model, tea.Cmd) {
	what, how := "the current changes", ""
	switch of {
	case "":
	case "all":
		what, how = "the whole project", securityWhole
	default:
		m.addBlock("notice", "Security review", "/security-review looks at the current changes, /security-review all at the whole project.")
		return m, nil
	}
	if m.busy || m.working {
		m.waitsForWork("security-review")
		return m, nil
	}
	if m.noModel() {
		m.addBlock("notice", "Security review", "Connect a model first: /connect, then /model.")
		return m, nil
	}
	if m.launch || m.root == "" {
		m.addBlock("notice", "Security review", "No project is open: open one first.")
		return m, nil
	}
	reviewModel := m.reviewModel
	if reviewModel == "" {
		reviewModel = m.modelName
	}
	m.busy, m.reviewing = true, true
	m.status = "Waiting for security review · " + reviewModel
	return m, m.runTurn(fmt.Sprintf(securityBrief, what, m.reviewedAgainst(), how))
}

// hookMoments are the moments a project hook can run at, in the guide's words.
var hookMoments = []struct{ name, when string }{
	{"start", "when Mr. Code opens the project; what it prints is shown and read"},
	{"message", "before each of your messages is sent; non-zero stops it"},
	{"before", "before every step that asks for approval; non-zero stops the step"},
	{"after", "after every step, with its result"},
	{"summary", "when the conversation is summarized"},
	{"stop", "when a turn ends, with how it ended and the last reply"},
}

// hooksText lists each moment, whether this project has a hook for it and
// whether it runs.
func (m *model) hooksText() string {
	if m.launch || m.root == "" {
		return "No project is open; hooks belong to a project, in its .mrcode/hooks folder."
	}
	dir := filepath.Join(m.root, ".mrcode", "hooks")
	var b strings.Builder
	for _, h := range hookMoments {
		state := "not set"
		if info, err := os.Stat(filepath.Join(dir, h.name)); err == nil && info.Mode().IsRegular() {
			switch {
			case !m.projectTrusted:
				state = "set · does not run: the project's own files are not in use (/trust)"
			case !m.hookTrusted(h.name):
				state = "set · does not run: new or changed since you said yes to it (/trust)"
			default:
				state = "set · runs"
			}
		}
		fmt.Fprintf(&b, "%-8s %s\n         %s\n", h.name, state, h.when)
	}
	fmt.Fprintf(&b, "\nAdd one: an executable file named after the moment in %s (PowerShell on Windows). It gets the step as JSON on stdin; hook_seconds in /settings is how long it may run.", dir)
	return b.String()
}

// exportChat writes the chat as Markdown: your words, Mr. Code's answers and
// each step's name. With no file named it goes to Downloads, or the home
// folder, never into the project.
func (m *model) exportChat(name string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Mr. Code chat · %s\n\n%s\n", filepath.Base(m.root), time.Now().Local().Format("2006-01-02 15:04"))
	written := 0
	for _, block := range m.blocks {
		at := ""
		if !block.at.IsZero() {
			at = " · " + block.at.Local().Format("15:04")
		}
		switch block.kind {
		case "user":
			fmt.Fprintf(&b, "\n## You%s\n\n%s\n", at, strings.TrimSpace(block.body))
		case "assistant":
			fmt.Fprintf(&b, "\n## %s%s\n\n%s\n", block.title, at, strings.TrimSpace(block.body))
		case "tool":
			fmt.Fprintf(&b, "\n- %s %s\n", strings.ToLower(block.toolState), block.title)
		default:
			continue
		}
		written++
	}
	if written == 0 {
		return "Nothing to save yet: this chat has no messages."
	}
	path := name
	if path == "" {
		home, _ := os.UserHomeDir()
		folder := filepath.Join(home, "Downloads")
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			folder = home
		}
		path = filepath.Join(folder, fmt.Sprintf("mrcode-%s-%s.md", filepath.Base(m.root), time.Now().Format("20060102-150405")))
	} else if home, _ := os.UserHomeDir(); strings.HasPrefix(path, "~") {
		path = folderPath(home, path)
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(m.root, path)
	}
	// O_EXCL also refuses a link, wherever it leads.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return "Not saved: " + path + " is already there, and /export never replaces a file. Name another."
	}
	if err == nil {
		_, err = file.WriteString(b.String())
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return "Not saved: " + err.Error()
	}
	return "Saved: " + path
}

// recapBrief is /recap's ask, answered in the side card so the work's
// conversation does not carry it.
const recapBrief = "Recap this chat in a few short lines: what I asked, what was decided, what was done and proven, and what is still open. Nothing else."

// initBrief is /init's ask: a read-only look whose list is kept in MRCODE.md.
const initBrief = "Read this project: its files, manifests, scripts and docs. Then reply with only a list of up to 8 short lines, each starting with \"- \", that someone new to it needs: what it is, how to install, build, test and run it, and where its main parts are. Write only what the files show."

func (m *model) handleInit() (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("init")
		return m, nil
	}
	if m.launch || m.root == "" {
		m.addBlock("notice", "Init", "No project is open: open one first.")
		return m, nil
	}
	if m.noModel() {
		m.addBlock("notice", "Init", "Connect a model first: /connect, then /model.")
		return m, nil
	}
	m.busy, m.reviewing, m.initing = true, true, true
	m.initFrom = len(m.blocks)
	m.status = "Reading the project"
	return m, m.runTurn(initBrief)
}

// keepInit keeps each line of the /init answer as a note in MRCODE.md.
func (m *model) keepInit() {
	reply := ""
	for i := len(m.blocks) - 1; i >= m.initFrom && i >= 0; i-- {
		if m.blocks[i].kind == "assistant" {
			reply = m.blocks[i].body
			break
		}
	}
	kept := 0
	for _, line := range strings.Split(reply, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "* ") {
			continue
		}
		if err := m.saveRecord("", strings.TrimSpace(line[2:])); err != nil {
			m.addBlock("notice", "Init", "MRCODE.md could not be written: "+err.Error())
			return
		}
		kept++
	}
	if kept == 0 {
		m.addBlock("notice", "Init", "The answer had no list to keep; nothing was written.")
		return
	}
	m.addBlock("notice", "Init", fmt.Sprintf("Kept %d lines in this project's MRCODE.md notes. The model reads them every turn; /memory shows them.", kept))
}

// effortLevels are Main's own levels as its provider lists them, or every
// level providers name when it lists none.
func (m *model) effortLevels() []string {
	levels := openai.AllEfforts
	if i := slices.IndexFunc(m.modelCatalog, func(entry openai.Model) bool { return entry.ID == m.modelName }); i >= 0 {
		if own, listed := m.modelCatalog[i].Efforts(); listed && len(own) > 0 {
			levels = own
		}
	}
	return append(slices.Clone(levels), openai.OwnEffort)
}

// loadEffort sets this project's effort, or the models' own when it has none.
func (m *model) loadEffort() {
	openai.SetEffort("")
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "effort")); m.stateDir != "" && err == nil && strings.TrimSpace(string(data)) != "" {
		openai.SetEffort(strings.TrimSpace(string(data)))
	}
}

// setEffort sets how hard the models think in this project, or shows it.
func (m *model) setEffort(level string) string {
	level = strings.ToLower(level)
	path := ""
	if m.stateDir != "" {
		path = filepath.Join(m.stateDir, "effort")
	}
	switch {
	case level == "":
		now := openai.CurrentEffort()
		if now == "" {
			now = "not set, so it follows the change"
		} else if now == openai.OwnEffort {
			now = "each model's own, always"
		}
		return "Effort in this project: " + now + ".\n/effort low, medium or high sets it for this project; /effort own keeps each model at its own level; /effort default lets it follow the change again."
	case level == "default":
		openai.SetEffort("")
		if path != "" {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return "Not saved: " + err.Error()
			}
		}
		return "Not set: each model keeps its own level, or gets the one the change calls for, as the card says."
	case slices.Contains(m.effortLevels(), level):
		if path == "" {
			return "No project is open: effort is kept per project."
		}
		if err := writeState(path, []byte(level), false); err != nil {
			return "Not saved: " + err.Error()
		}
		openai.SetEffort(level)
		if level == openai.OwnEffort {
			return "Effort: each model at its own level in this project, whatever the change."
		}
		return "Effort: " + level + " in this project, from the next message on. A model that refuses it answers at its own level."
	}
	return "Choose " + strings.Join(m.effortLevels(), ", ") + " or default."
}

type loopTickMsg struct{ gen int }

// handleLoop starts, shows or stops the message sent again and again.
func (m *model) handleLoop(arg string) tea.Cmd {
	if arg == "" {
		if m.loopPrompt == "" {
			m.addBlock("notice", "Loop", "No loop. /loop 10m <message> sends it every 10 minutes while Mr. Code is open; /loop stop ends it.")
		} else {
			m.addBlock("notice", "Loop", fmt.Sprintf("Every %s: %s\n/loop stop ends it.", m.loopEvery, m.loopPrompt))
		}
		return nil
	}
	if arg == "stop" {
		m.loopPrompt, m.loopEvery = "", 0
		m.loopGen++
		m.addBlock("notice", "Loop", "Stopped.")
		return nil
	}
	every, prompt, _ := strings.Cut(arg, " ")
	d, err := time.ParseDuration(every)
	if err != nil || strings.TrimSpace(prompt) == "" {
		m.addBlock("notice", "Loop", "Write how often (a minute or more), then the message: /loop 10m check the deploy")
		return nil
	}
	if d < time.Minute {
		d = time.Minute
	}
	m.loopGen++
	m.loopPrompt, m.loopEvery, m.loopChat = strings.TrimSpace(prompt), d, m.sessionPath
	m.addBlock("notice", "Loop", fmt.Sprintf("Every %s, while Mr. Code is open: %s\nA time that comes while he is busy is skipped. /loop stop ends it.", d, m.loopPrompt))
	gen := m.loopGen
	return tea.Tick(d, func(time.Time) tea.Msg { return loopTickMsg{gen} })
}

func (m *model) loopTick(msg loopTickMsg) tea.Cmd {
	if msg.gen != m.loopGen || m.loopPrompt == "" {
		return nil
	}
	if m.sessionPath != m.loopChat {
		// Another chat is open now: the loop was that chat's, and ends.
		m.addBlock("notice", "Loop", "Ended, as another chat is open now: "+m.loopPrompt)
		m.loopPrompt, m.loopEvery = "", 0
		return nil
	}
	next := tea.Tick(m.loopEvery, func(time.Time) tea.Msg { return loopTickMsg{msg.gen} })
	if m.busy || m.working || m.pending != nil || m.planReviewOpen() || m.client == nil {
		return next
	}
	return tea.Batch(m.sendMessage(m.loopPrompt), next)
}

func (m *model) addedFolders() []string {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "folders"))
	if err != nil {
		return nil
	}
	var list []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			list = append(list, line)
		}
	}
	return list
}

// handleAddDir lists, adds or removes the folders read without asking.
func (m *model) handleAddDir(arg string) string {
	if m.project == nil || m.launch || m.stateDir == "" {
		return "No project is open: added folders belong to a project."
	}
	list := m.addedFolders()
	remove := false
	if rest, ok := strings.CutPrefix(arg, "remove "); ok {
		arg, remove = strings.TrimSpace(rest), true
	}
	if arg == "" {
		if len(list) == 0 {
			return "No folders added. /add-dir <folder> lets Mr. Code read it without asking; a change there still asks."
		}
		return "Read without asking:\n" + strings.Join(list, "\n") + "\n/add-dir remove <folder> takes one off."
	}
	if home, err := os.UserHomeDir(); err == nil && (arg == "~" || strings.HasPrefix(arg, "~/")) {
		arg = filepath.Join(home, arg[1:])
	}
	if !filepath.IsAbs(arg) {
		arg = filepath.Join(m.root, arg)
	}
	arg = filepath.Clean(arg)
	if remove && !slices.Contains(list, arg) {
		return arg + " is not on the list."
	}
	if remove {
		list = slices.DeleteFunc(list, func(f string) bool { return f == arg })
	} else {
		if info, err := os.Stat(arg); err != nil || !info.IsDir() {
			return arg + " is not a folder."
		}
		if !slices.Contains(list, arg) {
			list = append(list, arg)
		}
	}
	if err := writeState(filepath.Join(m.stateDir, "folders"), []byte(strings.Join(list, "\n")+"\n"), false); err != nil {
		return "Not saved: " + err.Error()
	}
	m.project.SetAdded(list)
	if remove {
		m.shellNotes = append(m.shellNotes, agent.NotePrefix+"The owner took the folder "+arg+" off: reading there asks them again.")
		return "Taken off: " + arg + ". Reading it asks you again."
	}
	m.shellNotes = append(m.shellNotes, agent.NotePrefix+"The owner added the folder "+arg+": read files there with full paths, without asking. A change there still asks the owner.")
	return "Added: " + arg + ". Mr. Code reads it without asking, in this project, also next time; a change there still asks."
}

type changelogMsg string

// fetchChangelog reads the newest releases' notes.
func fetchChangelog() tea.Msg {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get("https://api.github.com/repos/CULTUREYES-stack/mr-code/releases?per_page=3")
	if err != nil {
		return changelogMsg("The releases could not be read: " + err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return changelogMsg(fmt.Sprintf("The releases could not be read (HTTP %d).", resp.StatusCode))
	}
	var releases []struct {
		Tag       string `json:"tag_name"`
		Body      string `json:"body"`
		Published string `json:"published_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return changelogMsg("The releases could not be read.")
	}
	var b strings.Builder
	for _, r := range releases {
		number := strings.TrimPrefix(r.Tag, "v")
		head := "Mr. Code " + number
		if len(r.Published) >= 10 {
			head += " · " + r.Published[:10]
		}
		if number == version {
			head += " · installed"
		}
		body := strings.TrimSpace(r.Body)
		if len(body) > 1500 {
			body = strings.ToValidUTF8(body[:1500], "") + "…"
		}
		fmt.Fprintf(&b, "%s\n%s\n\n", head, body)
	}
	if b.Len() == 0 {
		return changelogMsg("No releases yet.")
	}
	return changelogMsg(strings.TrimSpace(b.String()))
}

// effortMenu offers the chosen model's own effort levels, when it has any.
func (m *model) effortMenu(entry openai.Model) tea.Cmd {
	levels, listed := entry.Efforts()
	source := "its own levels"
	if !listed {
		levels, source = openai.AllEfforts, "its provider does not list its levels"
	}
	now := openai.CurrentEffort()
	if len(levels) == 0 {
		if now != "" && now != openai.OwnEffort {
			m.addBlock("notice", "Effort", entry.ID+" offers no choice of effort. "+m.setEffort("default"))
		}
		return nil
	}
	if now != "" && now != openai.OwnEffort && !slices.Contains(levels, now) {
		m.addBlock("notice", "Effort", entry.ID+" does not take "+now+". "+m.setEffort("default"))
		now = ""
	}
	if m.stateDir == "" || m.launch {
		return nil
	}
	own := "the model's own, always"
	if entry.Reasoning != nil && entry.Reasoning.Default != "" {
		own += ": " + entry.Reasoning.Default
	}
	items := []menuItem{{label: fmt.Sprintf("%-7s", "default"), detail: "follows the change, else the model's own", current: now == "", pick: func(m *model) tea.Cmd {
		m.addBlock("notice", "Effort", m.setEffort("default"))
		return nil
	}}, {label: fmt.Sprintf("%-7s", openai.OwnEffort), detail: own, current: now == openai.OwnEffort, pick: func(m *model) tea.Cmd {
		m.addBlock("notice", "Effort", m.setEffort(openai.OwnEffort))
		return nil
	}}}
	for _, level := range levels {
		detail := effortMeaning[level]
		if share := openRouterShare[level]; share != "" && m.baseURL == openRouterURL {
			// OpenRouter states the share itself: its own words are exact.
			detail = share
		}
		items = append(items, menuItem{label: fmt.Sprintf("%-7s", level), detail: detail, current: now == level, pick: func(m *model) tea.Cmd {
			m.addBlock("notice", "Effort", m.setEffort(level))
			return nil
		}})
	}
	m.openMenu("Effort · "+entry.ID+" · "+source, items)
	return nil
}

// effortMeaning says what each level does, the same for every provider.
var effortMeaning = map[string]string{
	"none":    "no reasoning; answers at once",
	"minimal": "a few words of reasoning",
	"low":     "short reasoning, quick replies",
	"medium":  "reasoning in proportion to the task",
	"high":    "thorough reasoning for hard problems",
	"xhigh":   "extended reasoning for long, multi-step work",
	"max":     "the most reasoning the model allows",
}

// openRouterShare is the part of the output budget OpenRouter gives to
// reasoning at each level, as its docs state.
var openRouterShare = map[string]string{
	"none":    "no reasoning",
	"minimal": "up to about 10% of the output budget on reasoning",
	"low":     "up to about 20% of the output budget on reasoning",
	"medium":  "up to about 50% of the output budget on reasoning",
	"high":    "up to about 80% of the output budget on reasoning",
	"xhigh":   "up to about 95% of the output budget on reasoning",
	"max":     "up to about 95% of the output budget on reasoning",
}
