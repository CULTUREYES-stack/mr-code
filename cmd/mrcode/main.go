package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	_ "github.com/CULTUREYES-stack/mr-code/internal/term"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var version = "dev"

type uiEvent struct {
	kind, text string
	call       provider.ToolCall
	failed     bool
}
type transcriptBlock struct {
	kind, title, body       string
	toolID, toolState       string
	toolName                string
	actor                   string
	groupOpen, foldedInFull bool
	open                    bool
	// folds marks a message that shows only its first lines until opened;
	// toMain one that was said to Main, which shows as one line.
	folds, toMain bool
	// beside marks a step of one that works beside Main, who does not wait.
	beside bool
	// detail is what the step actually did, shown when it is opened: the exact
	// command, its exit code and the files it touched.
	detail         string
	at             time.Time
	started, ended time.Time
	cacheBody      string
	cacheWidth     int
	cacheRender    string
	cacheOK        bool
	// grown is how much of a reply that is still being written is laid out for
	// good, and grownRender how it looks: only the rest is laid out again.
	grown       string
	grownRender string
	grownWidth  int
}

func (b transcriptBlock) elapsed() string {
	if b.started.IsZero() || b.ended.IsZero() {
		return ""
	}
	d := b.ended.Sub(b.started).Truncate(100 * time.Millisecond)
	if d < time.Second {
		return d.String()
	}
	return d.Truncate(time.Second).String()
}

type streamMsg uiEvent
type compactMsg struct {
	messages []provider.Message
	covered  int
	err      error
}

type turnDoneMsg struct {
	turn       agent.Turn
	err        error
	taskStatus string
	jobStep    string
	board      taskBoard
	shell      bool
}

type judgeEventMsg struct{ event agent.JudgeEvent }

// cardGrace is how long a new approval card ignores answer keys, so a key the
// owner was already pressing is not taken as the answer.
const cardGrace = 700 * time.Millisecond

type approvalMsg struct {
	ctx    context.Context // done once whoever asked no longer waits
	prompt string
	answer chan bool
	reply  chan string
	// secret is the name of a key the owner types unseen; it goes only to reply.
	secret string
	// then goes on with the answer to a question no turn waits for.
	then func(m *model, answer string) tea.Cmd
	// options are the answers a question offers; the owner picks one or types
	// their own.
	options []string
	// rules are what "for this session" and "always" allow, and rule names
	// them on the card. None means approve once or decline.
	rules []string
	rule  string
	tool  string
	// scope names what this step may touch, so the card can say what will
	// change and what will not.
	scope string
	// opened is when the card appeared. A key pressed just after, while the
	// owner was still typing something else, never answers it.
	opened time.Time
	// irreversible marks a step that cannot be undone, so the card says so.
	irreversible bool
	// choice is the highlighted answer; Enter takes it. A step that cannot
	// be undone starts on Decline.
	choice    int
	choiceSet bool
}

// answerOptions are the offered answers worth a row: short, one line, few.
func answerOptions(offered []string) []string {
	var options []string
	for _, option := range offered {
		if option = strings.Join(strings.Fields(ansi.Strip(option)), " "); option != "" && len(options) < 4 {
			options = append(options, option)
		}
	}
	return options
}

// ownerAnswer is what Enter sends on a question: the words typed, or the
// highlighted option. An option's number alone picks it.
func (a *approvalMsg) ownerAnswer(typed string) string {
	typed = strings.TrimSpace(typed)
	if len(a.options) == 0 {
		return typed
	}
	if typed == "" {
		return a.options[min(a.choice, len(a.options)-1)]
	}
	if n, err := strconv.Atoi(typed); err == nil && n >= 1 && n <= len(a.options) {
		return a.options[n-1]
	}
	return typed
}

// approvalChoices are the answers in the order the card lists them.
func (a *approvalMsg) approvalChoices() []string {
	if a.tool == "read folder" {
		// Looking in a folder takes many reads: one yes covers them.
		return []string{"session", "always", "decline"}
	}
	if len(a.rules) > 0 {
		return []string{"allow", "session", "always", "decline"}
	}
	return []string{"allow", "decline"}
}

// sessionScope is what "for this session" covers. Research goes from site to
// site, so for the web it is every page and search; "always" names the site.
func (a *approvalMsg) sessionScope() []string {
	if a.tool == "web" {
		return []string{"*"}
	}
	return a.rules
}

func (a *approvalMsg) sessionLabel() string {
	if a.tool == "web" {
		return "web pages and searches"
	}
	return a.rule
}

func (a *approvalMsg) highlighted() string {
	choices := a.approvalChoices()
	if !a.choiceSet {
		a.choiceSet = true
		if a.irreversible || a.tool == normalizeTool(plannedFileAction) {
			a.choice = len(choices) - 1
		}
	}
	return choices[min(a.choice, len(choices)-1)]
}

// gone says whoever asked no longer waits for the answer.
func (a *approvalMsg) gone() bool { return a.ctx == nil || a.ctx.Err() != nil }

type approvalDoneMsg struct{ approved bool }
type orchestraProofMsg struct {
	board taskBoard
	turn  time.Time
}

// commandsFromArgs reads the commands out of a run_command call.
func commandsFromArgs(raw json.RawMessage) []string {
	var a struct {
		Command  string
		Commands []string
	}
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	return slices.DeleteFunc(append([]string{a.Command}, a.Commands...), func(c string) bool { return strings.TrimSpace(c) == "" })
}

// commandFromArgs is those commands as one text, a line for each.
func commandFromArgs(raw json.RawMessage) (string, bool) {
	commands := commandsFromArgs(raw)
	return strings.Join(commands, "\n"), len(commands) > 0
}

// exitNote names how the step ended in the words the owner needs.
func exitNote(output string) string {
	if strings.HasPrefix(output, "ERROR:") {
		return "failed"
	}
	if strings.HasSuffix(strings.TrimSpace(output), "(exit 0)") {
		return "exit 0"
	}
	return ""
}

func displayToolResult(text string) string {
	text, _, _ = strings.Cut(text, "End your reply now") // said to the model alone
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"ERROR:", "Tool error:"} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
			message, rest, found := strings.Cut(text, "\n")
			message = friendlyError(fmt.Errorf("%s", message))
			if found && rest != "" {
				return message + "\n" + rest
			}
			return message
		}
	}
	return text
}

type editorDoneMsg struct {
	text string
	err  error
}
type connectionMsg struct {
	config         openai.Config
	client         *openai.Client
	models         []openai.Model
	err            error
	switchProvider bool
	quiet          bool
}
type slashCommand struct{ Name, Description string }

// boardMsg carries the plan's proof to the screen while the work runs.
type boardMsg struct{ board taskBoard }

var slashCommands = []slashCommand{
	{"state", "Card: where this project stands, its commit, changes and progress"},
	{"start", "Where you are and the one next step: model, plan, work"},
	{"stop", "Stop the work or the turn that is running"},
	{"open", "Show a long paste that was folded into one line"},
	{"help", "Show commands and keyboard shortcuts"},
	{"todo", "Show the task list"},
	{"clear", "Start a new conversation"},
	{"new", "Start a fresh session here, or a new project: /new <folder>"},
	{"compact", "Summarize the conversation now; add words to say what to keep"},
	{"sessions", "Your chats, in every project: open one or remove it; /sessions latest opens the last"},
	{"connect", "Set up a model provider or custom endpoint"},
	{"remember", "Keep the current key for every project (done on connect)"},
	{"status", "Card: the connection, models and installed version"},
	{"usage", "Card: what each model cost and the tokens used"},
	{"context", "The workspace, the model, and what each MCP server and skill takes"},
	{"project", "Open another project you worked on, or any folder"},
	{"permissions", "Choose what Mr. Code may do without asking in this project"},
	{"trust", "Use this project's own rules files, hooks and skills, or not"},
	{"model", "Browse provider models or set a review model"},
	{"update", "Check for an update and install it while you work"},
	{"restart", "Open Mr. Code again, on the installed version, with this chat"},
	{"lock", "Lock the project blueprint"},
	{"unlock", "Unlock the project blueprint"},
	{"close", "Close a plan whose checks all passed: once you judged what Mr. Code cannot check, or to leave an agreed change out"},
	{"diff", "Show the current changes, new files too"},
	{"undo", "See the latest step that changed files and undo it"},
	{"redo", "See the latest undone step and redo it"},
	{"rewind", "Rewind the chat, undo the last step, or clear the undo history"},
	{"doctor", "What needs mending here and how, then the facts"},
	{"instructions", "See your instruction files, clean them up or remove one"},
	{"proof", "Show recorded command outcomes for this workspace"},
	{"plan", "Draft a plan with acceptance checks before building"},
	{"work", "Start or continue the work on the approved plan; /work <message> tells him something first"},
	{"advisor", "Add, swap or remove an advisor: they read the whole at the start and at the end"},
	{"orchestra", "Choose the Coder model that makes the edits, or let Main make them"},
	{"specialist", "Assign a read-only model to a named specialty"},
	{"backup", "Models that go on when one runs out, at any provider, in your order"},
	{"team", "Show or choose the team: Main alone, with a Coder, advisors, specialists"},
	{"helper", "Run one request with another model as Main: /helper <model-id> <task>"},
	{"tab", "Tabs: switch, open a new one, or close this one"},
	{"discuss", "Discuss or investigate without editing the project"},
	{"mode", "Choose Guided or Developer mode"},
	{"review", "Ask the model to review the diff with read-only tools"},
	{"security-review", "Review the changes for security holes only, or the whole project: /security-review all"},
	{"hooks", "This project's hooks: each moment, whether it is set, and how to add one"},
	{"fresh", "Start a fresh context with a note: yours, or the one Mr. Code asked with"},
	{"handoff", "Export a portable session with its blueprint and command evidence"},
	{"import", "What other agents left here; /import chats brings their chats in, /import <file> a handoff"},
	{"skills", "See the skills, read one, turn one on, or bring in other agents'"},
	{"mcp", "Your MCP servers: add one from its page, connect, see tools, bring in other agents'"},
	{"shells", "Commands in the background: read one, type a line into it, or stop it"},
	{"windows", "Every open Mr. Code window: its project, its chat and what he is doing"},
	{"shortcut", "Your own keys: /shortcut ctrl+t /tab new; /shortcut ctrl+t takes it away"},
	{"worktree", "A separate copy of the project for this window; /worktree back brings its changes in"},
	{"schedule", "Run a task at set times, also while Mr. Code is closed: /schedule add daily 02:00 continue"},
	{"plugins", "Add plugin marketplaces and install plugins: skills and MCP servers"},
	{"btw", "Talk beside the work, which goes on; send it to the work if you want"},
	{"goal", "Plan toward a goal, or work on the open plan toward it, until its checks pass"},
	{"tui", "Toggle fullscreen or scrollback mode"},
	{"alerts", "Choose how Mr. Code tells you that work finished or needs you"},
	{"mouse", "Mouse on or off: scrolling, clicking rows, selecting text"},
	{"activity", "How much of each step you see: compact, normal, or full (verbose: each step with its output). Only the screen changes"},
	{"theme", "Choose the colors, background included"},
	{"rules", "See or remove what you allowed before"},
	{"fork", "Create a new session from the current conversation"},
	{"rename", "Rename the current session"},
	{"memory", "Your notes for this project, read by the model every turn"},
	{"settings", "Model, permissions, theme, and every limit, wait and size"},
	{"copy", "Copy the last reply"},
	{"export", "Save this chat as a Markdown file: /export, or /export <file>"},
	{"recap", "A few lines on this chat: asked, decided, done, still open (in a side card)"},
	{"init", "Read the project and keep how to install, build, test and run it in MRCODE.md"},
	{"effort", "How hard the models think in this project. After you pick a model, its own levels are offered, as its provider lists them; /effort <level> or /effort default also sets it"},
	{"route", "Which company serves the model on OpenRouter: /route fastest, cheapest, quickest or balanced"},
	{"loop", "Send a message again and again while Mr. Code is open: /loop 10m <message>, /loop stop"},
	{"add-dir", "Let Mr. Code read another folder without asking: /add-dir <folder>, /add-dir remove <folder>"},
	{"changelog", "What is new in the latest releases"},
	{"remote-control", "Phone remote: your Mr. Code session on your phone. Shows a QR to scan; /remote-control pair adds another phone; off and unlink end it"},
	{"quit", "Exit Mr. Code"},
}

type model struct {
	// infoCard shows a command's answer while work runs; cardMode routes
	// notes to it for the command being run.
	infoCard *infoCard
	cardMode bool
	// historyFrom is the project box the prompt history was read from.
	historyFrom string
	// specChoice is the highlighted answer on the plan card.
	specChoice int
	// lanes holds background Coder/advisor/check work while Main stays free,
	// under its own lock: the main loop and the tool goroutines both touch
	// them, and the model itself is copied by value.
	lanes *laneSet
	// menu is the open list of choices, if any.
	menu        *menu
	nextProject string
	// launch is set when Mr. Code was started in the home folder: no project
	// is open, so nothing is planned, changed or proven until one is opened.
	launch bool
	// openTool opens a project from the home folder; only the main turn has it.
	openTool agent.Tool
	// openAfterTurn is the project open_project named; the conversation moves
	// there when the turn ends. openSession is its name in that project.
	openAfterTurn, openSession string
	// rejoinPhone: this run opened a project the last one moved to with the
	// phone link on.
	rejoinPhone bool
	// newChat names the chat an editor opened, until it is first saved.
	newChat string
	// openWaits: the owner chose the folder, so the next word is theirs.
	openWaits bool
	// openGoesOn: the chat moves with a request still to do, which goes on there.
	openGoesOn bool
	// goOnDue: a resumed chat has an open plan, and the owner is asked about it.
	goOnDue bool
	// openContinue: the owner means earlier work there; its latest
	// conversation goes on.
	openContinue bool
	// hookWarned: a changed hook is reported once a session, not at every step.
	hookWarned map[string]bool
	// startSaid is what the project's start hook printed; the model reads it.
	startSaid string
	// workAfterTurn is set by start_work: the work turn starts when this
	// turn ends, unless the owner stopped it.
	workAfterTurn  bool
	asideAfterTurn agreedAside
	// reviewAfterTurn is set by start_work while a drafted plan waits: its
	// card opens when this turn ends.
	reviewAfterTurn bool
	workTool        agent.Tool
	// notify shows the owner what Mr. Code itself does (the checks it runs).
	notify func(string)
	// passing shows a small step in the status line, where it goes by; unset,
	// as in a run nobody watches, it is printed like the rest.
	passing func(string)
	// lastCtrlC is when Ctrl+C was pressed while idle.
	lastCtrlC time.Time
	// showBoard puts the plan's current proof on screen during work.
	showBoard func(taskBoard)
	// continueOpened starts the first turn in a project just opened from home.
	continueOpened bool
	activeSkills   []string
	mcpContext     context.Context
	mcpClients     map[string]mcpConnection
	mcpDisabled    map[string]bool
	connected      *atomic.Pointer[[]agent.Tool]
	connectedSays  *atomic.Pointer[string]
	mcpLabels      map[string]string
	mcpPending     int
	// mcpFailed is each server that did not connect, and why, in words.
	mcpFailed map[string]string
	// serversSaid is the last servers note the model was given in this chat,
	// so it hears again only when something changed.
	serversSaid, serversSaidIn string
	// serverStep is the model's mcp_servers step while the screen runs it;
	// serverWaits answers one whose connection is still being made.
	serverStep  *serverStep
	serverWaits map[string]chan string
	// serversTool adds, connects and installs servers and plugins; only the
	// main conversation has it.
	serversTool                                    agent.Tool
	modelName, reviewModel                         string
	baseURL, root, protocol                        string
	apiKey                                         string
	providerKeys                                   map[string]string
	stateDir, sessionPath                          string
	sessionDeletePending, instructionDeletePending string
	sessionDigest                                  sessionMark
	// gitStatus is taken once per conversation (gitStatusFor).
	gitStatus    []byte
	gitStatusFor string
	// ticking: the animation's clock runs (tick.go).
	ticking                  bool
	othersSaid               map[int]saidOf
	blueprintLocked          bool
	sessionPlan              string
	client                   *openai.Client
	apiStatus, updateVersion string
	// updateTold is the newer version this chat was told about; updatePutOff
	// the one the owner put off.
	updateTold, updatePutOff string
	updateInstalled          bool
	// updateReady names the version installed while this one runs.
	updateReady string
	// restart reopens Mr. Code on this chat once the screen closes.
	restart bool
	// restartWarned names the shells the owner was told a restart stops.
	restartWarned string
	// welcomeGit is the project's git state, read once for the start panel.
	welcomeGit       *stateOf
	updateInstalling bool
	checking         bool
	connectionStep   int
	// backups is shared by every role's connection; backupList is the
	// owner's order. While one is added from another provider, backupFrom
	// and backupModels are that provider and its list.
	backups      *provider.Backups
	backupList   []backupModel
	backupsBad   bool
	backupAdding bool
	backupFrom   *openai.Config
	backupModels []openai.Model
	// teamPlaces are team members on another provider than Main's; otherFor
	// is the role being chosen from another provider; knownKeys every key in
	// this window, by provider.
	teamPlaces map[string]backupModel
	// teamMissing is the last "not offered" line shown, so it is said once.
	teamMissing     string
	otherFor        string
	knownKeys       map[string]string
	connectionInput textinput.Model
	questionInput   textinput.Model
	// cardWriting is on while the owner writes words to go with their answer.
	cardWriting     bool
	connectionDraft openai.Config
	// connectionKind is the provider being connected, for one that asks for
	// the owner's own address first.
	connectionKind      string
	models              []string
	modelCatalog        []openai.Model
	catalogUpdated      time.Time
	modelPickerStage    int
	modelPickerIndex    int
	pickerAssignment    string
	modelSearch         textinput.Model
	catalogAfterConnect bool
	// switching: a provider is being opened, not only the one in use checked.
	switching bool
	// unsent is the message that waits in the box until a model is connected.
	unsent             string
	phoneBack          remoteBack
	phoneWaiting       []string // the waiting messages the phone wrote
	transcriptScrolled bool
	contextLimits      map[string]int
	// seen is what each model has shown at work, one record for every window.
	seen             *modelRecords
	lastPromptTokens int
	agent            *agent.Agent
	project          *tools.Project
	reviewTools      *agent.ToolRegistry
	sentPieces       map[string]sentPiece // the study, design and plan as last sent, under sentMu
	reviewing        bool
	stale            bool // only the end of the chat was drawn; the next tick draws it all
	drawn            drawnChat
	// initing is a /init turn: its list is kept in MRCODE.md when it ends.
	initing  bool
	initFrom int
	// loopPrompt is sent every loopEvery while Mr. Code is open (/loop).
	loopPrompt      string
	loopEvery       time.Duration
	loopGen         int
	loopChat        string
	guided          bool
	inline          bool
	board           taskBoard
	frame           int
	sel             selection
	inputSel        inputSelection
	wheeled         *wheeledInput
	draft           string // what was typed before the arrows brought an old message
	dragX, dragY    int
	dragging        bool
	working         bool
	workTask        string
	workStarted     time.Time
	reading         string
	readingBuffer   string
	readingCaptured bool
	foldedPastes    []string
	lastEsc         time.Time
	projectTrusted  bool
	draftReady      bool
	specCard        *specCard
	// headless is a run with no screen: nobody is there to answer a card.
	headless bool
	// allottedLast is how the plan was last logged as worked on.
	allottedLast   string
	mouseOn        bool
	themeName      string
	clipboardWrite func(string) error
	screen         string
	// permissionMode is this session's: "" asks, "edits" lets file changes
	// go ahead, "auto" lets all that can be undone go ahead, "trusted" lets
	// every step go ahead.
	permissionMode string
	// sessionRules are what the owner allowed "for this session".
	sessionRules []approvalRule
	// restrictions are the rows of /permissions, Restrictions, as they hold now.
	restrictions map[string]string
	// strayTold are the keys in files the last final proof named.
	strayTold []string
	// leaksTold: the same for private content in what ships.
	leaksTold []string
	// mending: a repair opened a task after every check had passed.
	mending bool
	// buildKeysTold: the same for a release that needs the owner's real keys.
	buildKeysTold []string
	// buildKeysNo is the release command the owner refused their keys.
	buildKeysNo string
	// leaksWhy says of each private file in what ships whether it could be left
	// out; leaksSaid is what went wrong without the others.
	leaksWhy, leaksSaid string
	// dataNo is the change to approved data the owner said no to in this work.
	dataNo string
	// testsTold is the last loss in the tests the model was sent to put back.
	testsTold string
	// mustTry: the open plan closes only after tries to break it.
	mustTry     bool
	judgeModels []string
	coderModel  string
	// coderHistory is what each Coder did in earlier handoffs of one task.
	coderHistory map[string][]provider.Message
	// advisorTalks is what each advisor read and said, by chat, then by its
	// role and model.
	advisorTalks map[string]map[string]advisorTalk
	// keptWords are instructions Main gave for a task before the work ran, by
	// plan and task, until they are handed over.
	keptWords map[string]string
	// handedWords are those each task was last handed over with.
	handedWords map[string]string
	// toldNoTools is the Main model the owner was told takes no tools.
	toldNoTools string
	// toolsSeen are the tools Main had so far in the conversation toolsSeenIn.
	toolsSeen   map[string]provider.ToolSpec
	toolsSeenIn string
	specialists map[string]string
	tabs        []tabContext
	tabIndex    int
	queued      []string
	// sendNow is set when the owner stopped a step so their message goes now.
	sendNow bool
	// shellNotes wait for the model: a command in the background ended.
	shellNotes []string
	// selfTurns counts the turns started for ended shells since the owner
	// last wrote.
	selfTurns int
	// chatNotes wait for the chat that started a shell, by its file.
	chatNotes map[string][]string
	// recordWarned is the plan text in MRCODE.md the owner was last told about.
	recordWarned string
	// waiting holds the messages of this turn the model has not read yet.
	waiting                                                      []string
	side                                                         *sideChat
	history                                                      []string
	historyPos                                                   int
	inlinePrinted                                                int
	promptTokens, outputTokens                                   int
	cachedPromptTokens, cacheWriteTokens, lastCachedPromptTokens int
	spend                                                        *spendMeter
	// textOnly holds the models that read no images.
	textOnly *sync.Map
	// focused is whether the terminal window is in front.
	focused     bool
	streamQueue chan tea.Msg
	// arrived is streamQueue as the screen takes it: see relay.
	arrived       <-chan tea.Msg
	messages      []provider.Message
	viewport      viewport.Model
	transcript    string
	toolRows      map[int]int
	activityFocus *int
	activityMode  string
	specReview    bool
	// specSelfOpened is when the plan card opened without the owner asking.
	// Then a letter is the start of a message, never an answer.
	specSelfOpened time.Time
	// cardLeft is the plan the owner closed without approving: the same text
	// never opens by itself again.
	cardLeft     string
	phaseStarted time.Time
	// lastPhase is the phase the clock on screen counts. Mr. Code's own checks
	// begin and end between two messages to the screen.
	lastPhase string
	// ownChecks counts Mr. Code's own checks running now.
	ownChecks int32
	// heardAt is when the model last sent anything (Unix nanoseconds).
	heardAt    int64
	streamBy   string // whose words the open block holds
	modelRetry string
	// retryNow ends the wait before the next try, on Ctrl+R.
	retryNow chan struct{}
	// windowLock is held while this window is open; windowSaid is the state
	// the other windows read; windowsSeen what this one last saw of them.
	windowLock     *os.File
	windowSaid     window
	windowsSeen    map[int]string
	windowsLooking bool
	// vimNormal: vim typing is in normal mode; vimPending holds a d waiting
	// for its second key.
	vimNormal bool
	// copyBox and copyOf: this window works in a separate copy of the
	// project whose box and folder these are.
	copyBox, copyOf string
	// commandsUsed counts the commands typed in this window, for one tip.
	commandsUsed map[string]int
	vimPending   string
	// footerBranch is the git branch the footer shows, when chosen.
	footerBranch    string
	orchestraRole   string
	atWork          []memberAtWork // who was asked and has not answered yet
	orchestraModel  string
	turnStopped     bool
	blocks          []transcriptBlock
	commandMatches  []slashCommand
	fileMatches     []string
	commandIndex    int
	showCommands    bool
	streamBlock     int
	input           textarea.Model
	width, height   int
	ready, busy     bool
	steer           chan string
	cancelTurn      context.CancelFunc
	cancelRequested bool
	turnStarted     time.Time
	status          string
	pending         *approvalMsg
	approvalOffset  int
	approvalQueue   chan approvalMsg
	// remote is the Nod phone bridge; nil until the screen starts, and it
	// stays idle unless the owner types /remote-control.
	remote *remote
}

type projectSwitch struct {
	level         string
	path, session string
	provider      providerProfile
	waits         bool
	resume        bool
	// remote: the phone link was on, so the project opened next joins it
	// under its own name.
	remote bool
}

func (p projectSwitch) Error() string { return "open project " + p.path }

// restartRequest opens the installed version on the same project and chat.
type restartRequest struct {
	root, chat string
	// remote: the phone link was on, so the new screen joins it again.
	remote bool
}

func (r restartRequest) Error() string { return "restart in " + r.root }

// exitCode ends a run without a screen: what it started is closed on the way
// out, which os.Exit in the middle would skip.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprintf("exit %d", int(c)) }

// startedAs is the program file this run was started from, before an update
// could move it aside.
var startedAs, _ = os.Executable()

func main() {
	// The browser starts Mr. Code as its extension's helper.
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "chrome-extension://") {
		if tools.RunBrowserHost(os.Args[1]) != nil {
			os.Exit(1)
		}
		return
	}
	args := os.Args
	// The version an update on Windows moved aside goes once it no longer runs.
	if updateOS == "windows" {
		_ = os.Remove(startedAs + ".old")
	}
	settingsNote = loadSettings()
	loadFoundKeys()
	loadCommitTasks()
	loadKeys()
	loadEditErrors()
	carriedRemote = os.Getenv(phoneOnEnv) != ""
	_ = os.Unsetenv(phoneOnEnv)
	for {
		err := run(args)
		var next projectSwitch
		var again restartRequest
		if errors.As(err, &again) {
			os.Exit(reopen(again))
		}
		if errors.As(err, &next) {
			args = append([]string{os.Args[0], "-C", next.path}, launchFlags(os.Args[1:])...)
			if next.resume {
				args = append(args, "-c")
			}
			openedSession, openedLevel, openedWaits = next.session, next.level, next.waits
			carriedProvider = &next.provider
			carriedRemote = next.remote
			continue
		}
		if err == nil {
			return
		}
		var code exitCode
		if errors.As(err, &code) {
			os.Exit(int(code)) // Said already.
		}
		fmt.Fprintln(os.Stderr, "mrcode:", err)
		os.Exit(1)
	}
}

// carriedRemote: the project left had the phone link on; the next one
// rejoins it.
var carriedRemote bool

// phoneOnEnv tells the program /restart starts that the phone link was on.
const phoneOnEnv = "MRCODE_PHONE_ON"

// settingsNote names a saved setting that could not be used.
var settingsNote string

// openedSession is the conversation carried from the home folder into the
// project the next run opens, or "".
var openedSession string

// openedLevel is the permission level the owner set in that conversation; it
// is the same session, so it goes along.
var openedLevel string

// openedWaits: the owner moved there by choice, so no turn starts by itself.
var openedWaits bool

// carriedProvider is the connection in use when the home folder handed over
// to a project: the conversation goes on with the same model and key.
var carriedProvider *providerProfile

// lastProjectFile records the project the home folder last handed over to,
// so "mrcode -c" from home finds that conversation again.
func lastProjectFile() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "last-project")
}

// launchFlags keeps the choices that hold for the whole launch, such as the
// sandbox, when Mr. Code moves into the project folder.
func launchFlags(args []string) []string {
	var kept []string
	for _, arg := range args {
		if arg == "--inline" || arg == "--trusted" || strings.HasPrefix(arg, "--sandbox-image=") || strings.HasPrefix(arg, "--editor=") {
			kept = append(kept, arg)
		}
	}
	return kept
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}
func (m *model) waitStream() tea.Cmd {
	return func() tea.Msg {
		if m.arrived != nil {
			return <-m.arrived
		}
		return <-m.streamQueue
	}
}

// frameTime is the shortest time between two drawings of a reply that grows. The
// terminal shows no more of them than that.
const frameTime = time.Second / 60

// relay takes everything from in the moment it comes and keeps it, in order,
// until the screen asks: a model is never held up by the drawing. Words that
// wait for the screen become one piece, and of a command's output, which
// comes whole each time, only the newest waits.
func relay(in <-chan tea.Msg) <-chan tea.Msg {
	out := make(chan tea.Msg)
	go func() {
		var waiting []tea.Msg
		var last time.Time
		for {
			var to chan tea.Msg
			var next tea.Msg
			var later <-chan time.Time
			if len(waiting) > 0 {
				words, _ := waiting[0].(streamMsg)
				soon := frameTime - time.Since(last)
				if len(waiting) == 1 && soon > 0 && (words.kind == "text" || words.kind == "thinking") {
					later = time.After(soon)
				} else {
					to, next = out, waiting[0]
				}
			}
			select {
			case msg := <-in:
				if n := len(waiting); n > 0 {
					before, _ := waiting[n-1].(streamMsg)
					if piece, _ := msg.(streamMsg); piece.kind == before.kind && piece.call.Role == before.call.Role && piece.call.ID == before.call.ID {
						switch piece.kind {
						case "text", "thinking":
							piece.text = before.text + piece.text
							waiting[n-1] = piece
							continue
						case "output":
							waiting[n-1] = piece
							continue
						}
					}
				}
				waiting = append(waiting, msg)
			case to <- next:
				waiting[0] = nil
				waiting, last = waiting[1:], time.Now()
			case <-later:
			}
		}
	}()
	return out
}

// laneEnded shows background work that ended, and goes on from it.
func (m *model) laneEnded(msg laneDoneMsg) tea.Cmd {
	note := m.laneNote(msg) // for Main; the owner reads the work itself
	if msg.told {
		return nil
	}
	if m.busy {
		// A lane the owner stopped on purpose is told, not a failure: Main
		// goes on with its turn. Only a real failure stops it.
		if msg.err != nil && !msg.stopped {
			if m.cancelTurn != nil {
				m.cancelTurn()
			}
			m.addBlock("notice", "Stopped", friendlyError(msg.err)+" · /work goes on")
			m.turnStopped = true
			return nil
		}
		if m.steer != nil {
			select {
			case m.steer <- agent.NotePrefix + note:
			default:
				m.shellNotes = append(m.shellNotes, agent.NotePrefix+note)
			}
		}
		return nil
	}
	if msg.err != nil && !msg.stopped {
		// Nothing was running: the reason shows, and the work does not go on.
		m.status = "Stopped: " + friendlyError(msg.err)
		return nil
	}
	if msg.stopped {
		// The owner stopped it on purpose: no turn was running to stop.
		return nil
	}
	return m.goOnFrom(note)
}
func waitApproval(ch <-chan approvalMsg) tea.Cmd { return func() tea.Msg { return <-ch } }
func (m *model) welcome() string {
	if m.welcomeGit == nil {
		// git is asked once; the panel is drawn again on every resize.
		s := m.readState()
		m.welcomeGit = &s
	}
	s := *m.welcomeGit
	ok, warn, bad := successStyle.Render, warningStyle.Render, errorStyle.Render
	var rows [][2]string
	project := accentStyle.Render(filepath.Base(m.root))
	if s.Branch != "" {
		project += dimStyle.Render(" · ") + toolStyle.Render(s.Branch)
		switch {
		case s.Dirty > 0 || s.Untracked > 0:
			project += dimStyle.Render(" · ") + warn(fmt.Sprintf("%d changed", s.Dirty+s.Untracked))
		case s.Pushed == "pushed":
			project += dimStyle.Render(" · ") + ok("✓ pushed")
		case strings.HasPrefix(s.Pushed, "not pushed"):
			project += dimStyle.Render(" · ") + warn("not pushed")
		}
	}
	rows = append(rows, [2]string{"Project", project})
	switch {
	case m.modelName == "":
		rows = append(rows, [2]string{"Model", bad("! none connected") + dimStyle.Render(" · /connect")})
	case m.apiStatus == "Connected":
		rows = append(rows, [2]string{"Model", shortModel(m.modelName) + "  " + ok("● connected")})
	case strings.Contains(m.apiStatus, "failed") || strings.HasPrefix(m.apiStatus, "Invalid"):
		rows = append(rows, [2]string{"Model", shortModel(m.modelName) + "  " + bad("! not connected") + dimStyle.Render(" · /connect")})
	case m.checking:
		rows = append(rows, [2]string{"Model", shortModel(m.modelName) + "  " + dimStyle.Render("● checking")})
	default:
		rows = append(rows, [2]string{"Model", shortModel(m.modelName) + "  " + dimStyle.Render("● "+strings.ToLower(strings.TrimSuffix(m.apiStatus, " · /connect")))})
	}
	var team []string
	if m.coderModel != "" {
		team = append(team, "Coder "+shortModel(m.coderModel))
	}
	if n := len(m.judgeModels); n > 0 {
		team = append(team, fmt.Sprintf("%d %s", n, plural(n, "advisor")))
	}
	rows = append(rows, [2]string{"Team", strings.Join(team, dimStyle.Render(" · "))})
	if _, _, record, open := m.openPlan(); open && !m.launch {
		plan := record.Name
		var done, total int
		if _, err := fmt.Sscanf(s.Proven, "%d/%d", &done, &total); err == nil && total > 0 {
			count := s.Proven
			if done == total && strings.HasSuffix(count, "proven") {
				plan += dimStyle.Render(" · ") + ok(count)
			} else {
				plan += dimStyle.Render(" · ") + warn(count)
			}
		}
		rows = append(rows, [2]string{"Plan", plan})
	} else if sessions, err := m.savedSessions(); err == nil && len(sessions) > 0 && m.sessionPath == "" && !m.launch {
		// A plan drafted in the last conversation is not lost by a fresh start.
		last := &model{root: m.root, stateDir: m.stateDir, sessionPath: filepath.Join(m.stateDir, sessions[0].id+".json")}
		if last.draftWaits() {
			rows = append(rows, [2]string{"Plan", warn("waits for your yes") + dimStyle.Render(" · /sessions latest")})
		}
	}
	if cost, _ := m.spendLine(); cost != "" {
		rows = append(rows, [2]string{"Spent", level(m.spendShare()).Render(cost)})
	}
	var lines []string
	for _, row := range rows {
		if row[1] != "" {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("%-9s", row[0]))+" "+row[1])
		}
	}
	title := brandBlue.Render("C") + brandViolet.Render("✓") + " " + accentBold.Render("Mr. Code") + dimStyle.Render(" "+version)
	if news := m.updateNews(); news != "" {
		title += "\n" + warningStyle.Render(news)
	}
	body := title + "\n\n" + strings.Join(lines, "\n")
	width := 0
	for _, line := range strings.Split(body, "\n") {
		width = max(width, ansi.StringWidth(line))
	}
	box := screenBox(body, min(width+6, max(20, m.width-2)), colAccent)
	next := "Say what you want."
	switch {
	case m.launch:
		next = "Say which project you mean, or name a new one."
	case m.modelName == "":
		next = "Connect a model with /connect, then say what you want."
	default:
		if sessions, err := m.savedSessions(); err == nil && len(sessions) > 0 {
			next = "Say what you want, or /sessions to continue."
		}
	}
	return "\n  " + strings.ReplaceAll(box, "\n", "\n  ") + "\n  " + dimStyle.Render(next)
}

func (m *model) Init() tea.Cmd {
	var check tea.Cmd
	if m.client != nil {
		check = m.checkConnection(openai.Config{}, false)
	}
	var update tea.Cmd
	if m.stateDir != "" && os.Getenv("MRCODE_NO_UPDATE") == "" {
		update = func() tea.Msg { return checkUpdate(false) }
	}
	var resume tea.Cmd
	if m.openWaits {
		m.openWaits = false
		m.addBlock("notice", "Project opened", m.root+"\nThis chat works here now. Say what to do next.")
	}
	if m.continueOpened && m.client == nil {
		m.continueOpened = false
		m.addBlock("notice", "Project opened", m.root+"\nNo model is connected here yet. /connect, then say continue.")
	}
	if m.continueOpened {
		m.continueOpened = false
		m.addBlock("notice", "Project opened", m.root)
		opened := agent.NotePrefix + "The project folder " + m.root + " is now open, with its own tools and storage. Continue with the owner's request from here"
		m.goOnDue = false // the owner's request moved here: it goes on
		if m.sessionPlan != "" && m.blueprintLocked {
			// A chat on the open plan goes on inside the work: Coder, file gate, proof.
			resume = m.startWork(opened + ", through the work on the approved plan, from the proof board.")
		} else {
			m.busy = true
			m.status = "Waiting for model · Esc cancels"
			resume = m.runTurn(opened + ".")
		}
	}
	if q := m.chooseQuestionWaiting(); q != nil && m.inEditor() {
		// An editor takes questions only within a turn: the answer is written.
		m.addBlock("notice", "Which plan waits for your answer", q.Question+"\n- "+strings.Join(q.Options, "\n- ")+"\nWrite the one you want.")
	} else if q != nil {
		m.goOnDue = false
		resume = tea.Batch(resume, m.askChooseQuestion(q))
	} else if ask := m.askToGoOn(); ask != nil {
		resume = ask
	}
	var phone tea.Cmd
	if m.rejoinPhone {
		m.rejoinPhone = false
		phone = m.handleRemote("/remote-control")
	}
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream(), check, update, m.started(), resume, m.reconnectMCP(), m.startHook(), m.lookAtWindows(), m.usageNote(), phone, tea.Batch(m.askPlaces()...))
}

// goOnYes is the answer that lets the open plan's work go on.
const goOnYes = "Continue"

// askToGoOn asks, after the brief of a resumed chat, whether the work on its
// open plan goes on. Nothing runs until the owner says so.
func (m *model) askToGoOn() tea.Cmd {
	due := m.goOnDue
	m.goOnDue = false
	if !due || m.inEditor() || m.client == nil || m.modelName == "" || m.busy || m.working {
		return nil
	}
	if q := m.chooseQuestionWaiting(); q != nil {
		// Which plan is the one question: going on is among its answers.
		return m.askChooseQuestion(q)
	}
	return m.putQuestion("Continue the work on the approved plan where it stopped?", []string{goOnYes, "Not now"}, func(m *model, answer string) tea.Cmd {
		switch answer {
		case goOnYes:
			return m.startWork("continue")
		case "", "Not now":
			m.status = "Ready"
			return nil
		}
		return m.sayWords(answer)
	})
}

// putQuestion asks the owner something outside a turn; then goes on with what
// they said, wherever they answered.
func (m *model) putQuestion(question string, options []string, then func(*model, string) tea.Cmd) tea.Cmd {
	ask := approvalMsg{ctx: context.Background(), prompt: question, reply: make(chan string, 1), options: options, then: then}
	return func() tea.Msg {
		m.approvalQueue <- ask
		return nil
	}
}

// goOnAfter goes on after a question's answer: the turn that asked reads it, or
// what was to follow begins.
func (m *model) goOnAfter(a *approvalMsg, answer string) tea.Cmd {
	if a.then == nil {
		return waitApproval(m.approvalQueue)
	}
	return tea.Batch(waitApproval(m.approvalQueue), a.then(m, answer))
}

func (m *model) checkConnection(config openai.Config, switchProvider bool) tea.Cmd {
	m.checking = true
	m.switching = m.switching || switchProvider
	client, named := m.client, config.Model
	if !switchProvider {
		named = m.modelName
	}
	return func() tea.Msg {
		result := connectionMsg{config: config, client: client, switchProvider: switchProvider}
		if switchProvider {
			result.client, result.err = openai.New(result.config)
		}
		if result.err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			result.models, result.err = result.client.Models(ctx)
			if errors.Is(result.err, openai.ErrNoList) && named != "" {
				// The owner named the model, so it works without a list.
				result.models, result.err = []openai.Model{{ID: named}}, nil
			}
		}
		return result
	}
}

func (m *model) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	// A whole word that arrives at once, as dictation and fast typing send
	// it, is text: "left", "up" or "enter" is never the key of that name.
	if key, ok := msg.(tea.KeyMsg); ok && key.Type == tea.KeyRunes && len(key.Runes) > 1 {
		key.Paste = true
		msg = key
	}
	// The phone mirror runs last, after every other hook has settled the
	// state; with no Nod connection it returns at once.
	defer m.remoteAfterUpdate()
	wasWorking := m.busy || m.working
	previousTurn := m.turnStarted
	if m.lastPhase == "" {
		m.lastPhase = m.turnPhase()
	}
	defer func() {
		phase := m.turnPhase()
		if m.busy && (phase != m.lastPhase || m.turnStarted != previousTurn) {
			m.phaseStarted = time.Now()
		}
		m.lastPhase = phase
		m.tellUpdate()
		if m.busy && m.turnStarted != previousTurn {
			m.turnStopped = false
			m.modelRetry = ""
			m.orchestraRole, m.orchestraModel, m.atWork = "", "", nil
		}
	}()
	defer func() {
		if !wasWorking && (m.busy || m.working) {
			cmd = tea.Batch(cmd, m.started())
		}
		if _, ended := msg.(turnDoneMsg); ended && !m.busy && !m.working {
			cmd = tea.Batch(cmd, m.refreshLimits(), m.stopHook(m.status))
		}
		m.sayWindow()
	}()
	defer func() {
		if !m.inline || m.busy || m.inlinePrinted >= len(m.blocks) {
			return
		}
		var output strings.Builder
		for i := m.inlinePrinted; i < len(m.blocks); i++ {
			end := m.activityEnd(i)
			if last, own := m.ownRun(i, end); own {
				i = last - 1
				continue
			}
			if end > i {
				fmt.Fprintf(&output, "\n%s\n", m.activitySummary(i, end))
				i = end - 1
				continue
			}
			block := m.blocks[i]
			if block.kind == "tool" {
				fmt.Fprintf(&output, "\n%s · %s\n", block.title, block.toolState)
				if m.toolOutputOpen(block) {
					fmt.Fprintln(&output, block.body)
				}
			} else {
				fmt.Fprintf(&output, "\n%s\n%s\n", block.title, ansi.Strip(block.body))
			}
		}
		m.inlinePrinted = len(m.blocks)
		if output.Len() != 0 {
			text := output.String()
			if noColor {
				text = dropColors(text)
			}
			cmd = tea.Batch(cmd, tea.Println(text))
		}
	}()
	switch msg := msg.(type) {
	case serverAsk:
		return m, tea.Batch(m.waitStream(), m.runServerAsk(msg))
	case mcpResult:
		if reply, ok := m.serverWaits[msg.name]; ok {
			delete(m.serverWaits, msg.name)
			defer func() { reply <- m.serverOutcome(msg.name) }()
		}
		m.mcpPending = max(0, m.mcpPending-1)
		if m.mcpFailed == nil {
			m.mcpFailed = make(map[string]string)
		}
		if msg.err != nil {
			msg.err = errors.New(m.project.Hide(msg.err.Error()))
			m.mcpFailed[msg.name] = msg.err.Error()
			if msg.quiet && !msg.guest {
				return m, nil
			}
			body := msg.name + " · " + msg.err.Error()
			if profile, ok := m.mcpProfileOf(msg.name, discoverMCPHere(m)); ok {
				body += "\nTo connect: it " + profile.toConnect() + "."
			}
			m.mcpNotice("MCP servers", body)
			return m, nil
		}
		var candidates []agent.Tool
		for _, server := range m.mcpClients {
			candidates = append(candidates, server.tools...)
		}
		candidates = append(candidates, msg.connection.tools...)
		_, err := agent.NewToolRegistry(candidates...)
		if err == nil && !msg.guest {
			var data []byte
			// Connected by the owner here, so it goes on starting here.
			msg.connection.profile.Here = msg.connection.profile.Here || !msg.quiet && sharedMCP()[msg.name].Here
			data, err = json.MarshalIndent(msg.connection.profile, "", "  ")
			if err == nil {
				err = writeState(filepath.Join(m.settingsDir(), "mcps", msg.name+".json"), data, false)
				m.shareMCP(msg.name, msg.connection.profile)
			}
		}
		if err != nil {
			m.mcpFailed[msg.name] = err.Error()
			if !msg.quiet || msg.guest {
				m.mcpNotice("MCP servers", msg.name+" · "+err.Error())
			}
			return m, func() tea.Msg { _ = msg.connection.session.Close(); return nil }
		}
		m.mcpClients[msg.name] = msg.connection
		delete(m.mcpFailed, msg.name)
		m.shareConnected()
		if m.mcpLabels == nil {
			m.mcpLabels = make(map[string]string)
		}
		for qualified, label := range msg.connection.labels {
			m.mcpLabels[qualified] = label
		}
		if !msg.quiet {
			m.mcpNotice("MCP servers", fmt.Sprintf("%s connected · %d tools", msg.name, len(msg.connection.tools)))
		}
		return m, nil
	case memberUsage:
		main, cached := m.lastPromptTokens, m.lastCachedPromptTokens
		next, cmd := m.Update(msg.Usage)
		m.lastPromptTokens, m.lastCachedPromptTokens = main, cached
		return next, cmd
	case provider.Usage:
		m.promptTokens += msg.PromptTokens
		m.outputTokens += msg.CompletionTokens
		m.cachedPromptTokens += msg.CachedTokens
		m.cacheWriteTokens += msg.CacheWriteTokens
		m.lastPromptTokens = msg.PromptTokens
		m.lastCachedPromptTokens = msg.CachedTokens
		if said := m.spend.notice(); said != "" {
			m.addBlock("notice", "Cost", said)
			if strings.Contains(said, "% of its") {
				m.alert("this chat nears the spend limit you set")
			} else {
				m.alert("this chat passed the amount you set")
			}
		}
		return m, m.waitStream()
	case updateMsg:
		if m.updateInstalled {
			return m, nil
		}
		if m.updatePutOff == "" {
			later, _ := readSetting("", "update-later")
			m.updatePutOff = string(later)
		}
		if msg.err == nil && (msg.requested || msg.tag != m.updatePutOff) {
			m.updateVersion = msg.tag
		}
		if msg.requested {
			m.updateTold = m.updateNews() // told here, so tellUpdate does not repeat it
			body := "Mr. Code " + version + " is up to date."
			switch {
			case msg.err != nil:
				body = msg.err.Error()
			case msg.tag != "":
				body = msg.tag + " is available. /update install puts it in place while you work; /restart opens it."
			}
			m.addBlock("notice", "Update", body)
		}
		// An open window looks again later, also after it found one.
		if !msg.requested && !msg.once && m.stateDir != "" && os.Getenv("MRCODE_NO_UPDATE") == "" {
			return m, updateLater()
		}
		return m, nil
	case updateInstalledMsg:
		m.updateInstalling = false
		if msg.err != nil {
			body := msg.err.Error() + "\nTry /update install again or run mrcode update from your regular shell."
			if strings.TrimSpace(msg.output) != "" {
				body += "\n\n" + strings.TrimSpace(msg.output)
			}
			m.addBlock("notice", "Update failed", body)
		} else {
			m.updateInstalled, m.updateReady = true, m.updateVersion
			m.updateVersion = ""
			m.updateTold = m.updateNews() // told here, so tellUpdate does not repeat it
			body := "/restart opens the new version, on this same chat."
			if strings.TrimSpace(msg.output) != "" {
				body = strings.TrimSpace(msg.output) + "\n\n" + body
			}
			m.addBlock("notice", "Update installed", body)
		}
		return m, nil
	case loopTickMsg:
		return m, m.loopTick(msg)
	case changelogMsg:
		m.status = "Ready"
		m.addBlock("notice", "Changelog", string(msg))
		return m, nil
	case shellEndMsg:
		return m, tea.Batch(m.waitStream(), m.shellEnded(msg.view))
	case planFileMsg:
		if msg.err != nil {
			m.addBlock("notice", "Blueprint", msg.err.Error())
			return m, nil
		}
		if msg.about != "" {
			m.addBlock("notice", "Your plan", "What it lacks: "+msg.about+".")
		}
		return m.runTaskCommand("plan", "/plan review")
	case compactMsg:
		m.busy, m.cancelTurn, m.status = false, nil, "Ready"
		if msg.err != nil {
			m.addBlock("notice", "Not summarized", friendlyError(msg.err))
			return m, nil
		}
		m.messages = msg.messages
		m.serversSaid = "" // It may be in what was summarized.
		if err := m.saveSession(m.messages); err != nil {
			m.addBlock("notice", "Not saved", err.Error())
		}
		m.addBlock("notice", "Summarized", fmt.Sprintf("%d messages were summarized. Every message is still saved.", msg.covered))
		return m, m.sendQueued()
	case connectionMsg:
		m.checking = false
		if msg.switchProvider {
			m.switching = false
		} else if msg.client != nil && msg.client != m.client {
			// The list of a provider left meanwhile.
			return m, nil
		}
		if msg.err != nil && msg.quiet {
			return m, nil
		}
		if msg.err != nil {
			if !msg.switchProvider || m.client == nil {
				m.apiStatus = "Check failed · /connect"
			}
			// Only the provider being opened answers for its list; a check of
			// the one in use may end first.
			opened := msg.switchProvider && m.catalogAfterConnect
			if msg.switchProvider {
				m.catalogAfterConnect = false
			}
			if msg.switchProvider && errors.Is(msg.err, openai.ErrNoList) {
				return m, m.askModelID(msg.config)
			}
			m.addBlock("notice", "API connection", friendlyError(msg.err))
			if msg.switchProvider && m.backupAdding {
				m.backupAdding = false
				m.backupMenu("")
				return m, nil
			}
			if msg.switchProvider && m.otherFor != "" {
				m.otherFor = ""
				m.teamMenu()
				return m, nil
			}
			if opened {
				return m, m.enterPicker(1)
			}
			return m, nil
		}
		if msg.switchProvider && (m.backupAdding || m.otherFor != "" || m.modelName != "" && msg.config.Model == "") {
			// Another provider's list opens beside the one in use. Main moves
			// there when a model of it is chosen, not before.
			if len(msg.models) == 0 {
				return m, m.askModelID(msg.config)
			}
			return m, m.backupCatalog(msg)
		}
		if msg.switchProvider {
			cmd = m.moveMain(msg.client, msg.config)
			if m.modelName == "" && !m.catalogAfterConnect {
				m.addBlock("notice", "Model catalog ready", "Use /model to choose a model.")
			}
		}
		m.useCatalog(msg.models)
		if msg.switchProvider && m.catalogAfterConnect {
			m.catalogAfterConnect = false
			return m, tea.Batch(cmd, m.enterPicker(2))
		}
		return m, cmd
	case factsMsg:
		m.useFacts(msg)
		return m, nil
	case registryMsg:
		return m, m.registryResult(msg)
	case serverSaidMsg:
		if msg.title == "" {
			return m, m.queueEnter(msg.text)
		}
		m.addBlock("notice", msg.title, msg.text)
		return m, nil
	case installAllMsg:
		return m, m.installAllStep(msg)
	case appsMsg:
		m.appsMenu(msg)
	case pluginsMsg:
		m.addBlock("notice", msg.title, msg.text)
		if msg.open != nil && m.menu == nil && m.pending == nil {
			msg.open(m)
		}
		return m, nil
	case keySavedMsg:
		if msg.err != nil {
			m.addBlock("notice", "Provider key", "Connected, but the key could not be kept for other projects: "+msg.err.Error()+". /remember tries again; a key in the environment also works.")
		} else {
			m.addBlock("notice", "Provider key", "Kept in the system credential store, so every project on this computer starts connected. A key in the environment comes first.")
		}
		return m, nil
	case editorDoneMsg:
		if msg.err != nil {
			m.addBlock("notice", "Editor", msg.err.Error())
			return m, nil
		}
		m.input.SetValue(msg.text)
		m.input.CursorEnd()
		m.status = "Draft returned from your editor · Enter sends"
		return m, nil
	case tea.WindowSizeMsg:
		if m.ready && msg.Width == m.width && msg.Height == m.height {
			// The regular repaint: the screen is drawn whole again.
			return m, nil
		}
		m.sel = selection{}
		resized := m.ready
		m.width, m.height = msg.Width, msg.Height
		if !m.ready {
			m.viewport = viewport.New(msg.Width, max(3, msg.Height-12))
			m.viewport.SetContent(m.transcript)
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = max(3, msg.Height-12)
		}
		m.input.SetWidth(max(1, msg.Width-6))
		m.connectionInput.Width = max(1, msg.Width-8)
		m.modelSearch.Width = max(1, msg.Width-8)
		m.refreshTranscript()
		// A resized terminal cuts or shifts the rows it shows, and only the
		// changed part of the header is redrawn: the whole screen is drawn again.
		if resized && !m.inline {
			return m, tea.ClearScreen
		}
		return m, nil

	case sideMsg:
		return m, m.handleSide(msg)

	case judgeEventMsg:
		// A new speaker starts a new block.
		m.streamBlock = 0
		switch event := &msg.event; {
		case event.Kind == "start" && !strings.HasPrefix(event.Role, "Coder"):
			event.Text = "" // the question is between him and them; the header says who works
		case event.Kind == "error" && !strings.HasPrefix(event.Role, "Coder"):
			logEvent("advisors", event.Model+" could not answer: "+event.Text, nil)
			event.Text = "Could not answer: " + ansi.Truncate(firstLineOf(event.Text), 160, "…")
		}
		if msg.event.Role != "" {
			title := msg.event.Role
			if msg.event.Model != "" {
				title += " · " + msg.event.Model
			}
			if msg.event.Text != "" {
				m.addBlock("notice", title, saidToMain(msg.event))
				m.foldAdvice(msg.event)
			}
			// Back to Main, which has no label of its own when it works alone.
			m.memberEvent(msg.event)
			return m, m.waitStream()
		}
		prefix := "■"
		if msg.event.Kind == "say" {
			prefix = "●"
		}
		if msg.event.Text != "" {
			m.addBlock("notice", fmt.Sprintf("%s %s (%s)", prefix, msg.event.Model, msg.event.Kind), saidToMain(msg.event))
			m.foldAdvice(msg.event)
		}
		switch msg.event.Kind {
		case "start":
			m.status = "Waiting for review · Esc cancels"
		case "ok", "say", "error":
			m.status = "Waiting for model · Esc cancels"
		}
		return m, m.waitStream()
	case boardMsg:
		if m.blueprintLocked && msg.board.SpecID == m.readSpec().ID {
			m.board = msg.board
		}
		return m, m.waitStream()
	case orchestraProofMsg:
		if m.blueprintLocked && msg.turn == m.turnStarted && msg.board.SpecID == m.readSpec().ID && msg.board.WorkspaceID != "" {
			m.board = msg.board
		}
		return m, nil
	case streamMsg:
		event := uiEvent(msg)
		m.handleEvent(event)
		if event.kind == "result" && projectChange(event.call) && m.blueprintLocked && m.project != nil {
			turn, settled := m.turnStarted, withTries(context.Background())
			return m, tea.Batch(m.waitStream(), func() tea.Msg {
				ctx, cancel := context.WithTimeout(settled, 750*time.Millisecond)
				defer cancel()
				board, _ := m.evaluateSpec(ctx, m.readSpec())
				return orchestraProofMsg{board: board, turn: turn}
			})
		}
		return m, m.waitStream()
	case tickMsg:
		return m, m.handleTick()
	case dragScrollMsg:
		m.dragging = false
		if m.sel.active {
			m.extendSelection(m.dragY, m.dragX)
		}
		return m, m.dragOn(m.dragX, m.dragY)
	case tea.MouseMsg:
		switch {
		case m.inputSel.dragging && msg.Action == tea.MouseActionMotion:
			m.dragInput(msg.X, msg.Y)
			return m, nil
		case m.inputSel.dragging && msg.Action == tea.MouseActionRelease:
			m.releaseInput(msg.X, msg.Y)
			return m, m.input.Focus()
		case msg.Action == tea.MouseActionRelease && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 && m.menu == nil && m.onLatest(msg.X, msg.Y):
			m.sel = selection{}
			m.followOutput()
			return m, nil
		case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
			if m.boxOpen() {
				if at, inside := m.inputAt(msg.X, msg.Y); inside && !m.onLatest(msg.X, msg.Y) {
					m.sel = selection{}
					m.pressInput(at)
					return m, nil
				}
			}
			m.inputSel = inputSelection{}
			m.beginSelection(msg.Y, msg.X)
			return m, nil
		case msg.Action == tea.MouseActionMotion && m.sel.active:
			m.extendSelection(msg.Y, msg.X)
			if m.sel.focus != m.sel.anchor || m.sel.focusCol != m.sel.anchorCol {
				m.transcriptScrolled = true
			}
			return m, m.dragOn(msg.X, msg.Y)
		case msg.Action == tea.MouseActionRelease && m.sel.active:
			m.extendSelection(msg.Y, msg.X)
			if m.sel.anchor != m.sel.focus || m.sel.anchorCol != m.sel.focusCol {
				m.copySelection()
				return m, nil
			}
			m.sel = selection{}
			planOpen := m.planReviewOpen()
			if m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 && m.menu == nil && msg.Y == m.height-footerRows && (!m.inline || m.busy) && m.clickFooter(msg.X) {
				return m, nil
			}
			if !planOpen && m.planReviewReady() && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 &&
				msg.Y == m.planLineRow() && (!m.inline || m.busy) {
				m.specReview, m.specSelfOpened = true, time.Time{}
				m.approvalOffset = 0
				return m, nil
			}
			if !planOpen && m.pending == nil && m.modelPickerStage == 0 && !m.showCommands && m.connectionStep == 0 {
				m.clickTool(msg.Y)
			}
			return m, nil
		}
		if msg.Button != tea.MouseButtonWheelUp && msg.Button != tea.MouseButtonWheelDown {
			return m, nil
		}
		up := msg.Button == tea.MouseButtonWheelUp
		if m.boxOpen() && m.wheelInput(msg.X, msg.Y, up) {
			return m, nil
		}
		if !m.sel.chat {
			m.sel = selection{}
		}
		if m.infoCard != nil || m.side != nil {
			// Over the card, the wheel scrolls the card.
			chatRows := m.height - lipgloss.Height(m.panel()) - m.headerRows() - footerRows
			if msg.Y >= m.headerRows()+max(0, chatRows) && m.scrollCard(up, 3) {
				return m, nil
			}
		}
		// Over the chat the wheel scrolls the chat, even with a card open, so
		// what led to a question or a plan can be read; over the card, the card.
		chatRows := m.height - lipgloss.Height(m.panel()) - m.headerRows() - footerRows
		overChat := chatRows > 0 && msg.Y >= m.headerRows() && msg.Y < m.headerRows()+chatRows
		if (m.pending != nil || m.modelPickerStage != 0 || m.showCommands || m.planReviewOpen()) && !overChat {
			key := tea.KeyPgDown
			if up {
				key = tea.KeyPgUp
			}
			return m.Update(tea.KeyMsg{Type: key})
		}
		m.viewport = m.transcriptViewport(m.panel())
		if up {
			m.viewport.ScrollUp(3)
		} else {
			m.viewport.ScrollDown(3)
		}
		m.transcriptScrolled = !m.viewport.AtBottom()
		if m.sel.active {
			// The wheel during a drag: the selection goes on to the pointer.
			m.transcriptScrolled = true
			m.extendSelection(msg.Y, msg.X)
		}
		return m, nil
	case windowsMsg:
		m.windowsLooking = false
		return m, m.lookAtWindows()
	case startSaidMsg:
		if msg.said != "" {
			m.startSaid = msg.said[:min(len(msg.said), 8<<10)]
			logEvent("hook", "start hook: "+firstLineOf(m.startSaid), nil)
			m.status = "Start hook ran"
		}
		return m, nil
	case tea.FocusMsg:
		m.focused = true
		look := m.lookAtWindows()
		if !m.inline {
			// Coming back to the window draws it whole: whatever moved the
			// rows while it was away is gone.
			return m, tea.Batch(tea.ClearScreen, look)
		}
		return m, look
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case remoteLinkMsg:
		m.remoteShowLink(msg)
		return m, nil
	case remoteStartedMsg:
		return m, m.remoteStarted(msg)
	case remoteAnswerMsg:
		if m.remote != nil {
			m.remote.took = max(m.remote.took, msg.n)
		}
		return m, m.remoteApplyAnswer(msg)
	case remoteMessageMsg:
		if m.remote != nil {
			m.remote.took = max(m.remote.took, msg.n)
		}
		for _, picture := range msg.more {
			token, err := m.attachImage(picture, "picture")
			if err != nil {
				m.addBlock("notice", "Picture", "Not attached: "+err.Error())
				return m, nil
			}
			msg.text = strings.TrimSpace(token + " " + msg.text)
		}
		return m, m.remoteMessage(msg.text, msg.image, msg.name)
	case remoteServersMsg:
		if m.remote != nil {
			m.remote.took = max(m.remote.took, msg.n)
		}
		return m, m.editorServers(msg.servers)
	case remoteStopMsg:
		var left tea.Cmd
		if m.pending != nil {
			_, left = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		}
		if m.busy && !msg.leaving && !m.cancelRequested {
			if m.cancelTurn != nil {
				m.cancelTurn()
			}
			m.cancelRequested = true
			m.status = "Cancelling"
		}
		return m, left
	case remoteUnlinkedMsg:
		m.remoteUnlinked(msg)
		return m, nil
	case remoteClosedMsg:
		if m.inEditor() {
			return m, tea.Quit
		}
		return m, m.remoteLost()
	case remoteRejoinMsg:
		return m, m.remoteRejoined(msg)
	case approvalMsg:
		m.keepCardWords()
		msg.opened = time.Now()
		m.pending = &msg
		m.alert(msg.title() + " waits for your answer")
		m.approvalOffset = 0
		// The waiting step's row now says it waits for the owner.
		m.refreshTranscript()
		if msg.reply != nil {
			m.questionInput = textinput.New()
			m.questionInput.CharLimit = 0
			m.questionInput.Width = max(1, m.width-10)
			if msg.secret != "" {
				m.questionInput.EchoMode = textinput.EchoPassword
				m.questionInput.Placeholder = "paste the key here"
			}
			m.status = "Waiting for your answer"
			return m, m.questionInput.Focus()
		}
		m.status = "Waiting for your approval"
		return m, nil
	case approvalDoneMsg:
		m.refreshTranscript()
		if !m.busy && !m.working && m.pending == nil && !m.planReviewOpen() {
			// With no turn to end, what waited for the card goes now.
			if cmd := m.sendQueued(); cmd != nil {
				return m, tea.Batch(waitApproval(m.approvalQueue), cmd)
			}
		}
		if !m.busy {
			return m, waitApproval(m.approvalQueue)
		}
		if msg.approved {
			m.status = "Running approved action"
		} else {
			m.status = "Action denied"
		}
		return m, waitApproval(m.approvalQueue)
	case laneDoneMsg:
		return m, tea.Batch(m.waitStream(), m.laneEnded(msg))
	case turnDoneMsg:
		m.refreshBranch()
		// A tip belongs to the turn it came in; the next turn finds its own.
		shownTip.Store("")
		for i := range m.blocks {
			if m.blocks[i].toolName == "thinking" && m.blocks[i].toolState == "Running" {
				m.blocks[i].toolState, m.blocks[i].ended = "Done", time.Now()
			}
		}
		m.busy = false
		m.modelRetry = ""
		// A card that waits says so itself: nothing stopped.
		m.turnStopped = msg.err != nil || msg.turn.NeedsOwner && (m.working || !m.draftWaits())
		m.reviewing = false
		if m.initing {
			m.initing = false
			if msg.err == nil {
				m.keepInit()
			}
		}
		m.cancelTurn = nil
		m.cancelRequested = false
		m.turnStarted = time.Time{}
		m.streamBlock = 0
		next := m.waitStream()
		if m.pending != nil && m.pending.gone() {
			// Nobody waits for this card now; the next one can still open.
			m.pending = nil
			m.questionInput.Reset()
			next = tea.Batch(next, waitApproval(m.approvalQueue))
		}
		for i := range m.blocks {
			if m.blocks[i].toolState == "Running" {
				m.blocks[i].toolState = "Interrupted"
				m.blocks[i].ended = time.Now()
			}
		}
		m.refreshTranscript()
		if len(msg.turn.Messages) > 0 {
			m.messages = msg.turn.Messages
			m.maybeName()
		}
		if m.openAfterTurn != "" {
			path, cont := m.openAfterTurn, m.openContinue
			m.openGoesOn = true
			m.openAfterTurn, m.openContinue = "", false
			// The tool already told the model the project is open, so the move
			// happens unless the owner stopped the turn.
			if !errors.Is(msg.err, context.Canceled) {
				name, err := m.carryToProject(path, cont)
				if err == nil {
					m.nextProject, m.openSession = path, name
					return m, tea.Quit
				}
				m.addBlock("notice", "Project", "Could not open "+path+": "+err.Error())
			}
		}

		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.addBlock("notice", "Mr. Code", "Cancelled.")
				m.status = "Cancelled"
				if m.working {
					m.addBlock("notice", "Stopped", "You stopped it. Nothing was undone · /work goes on")
				}
			} else if m.working {
				// The work's own pause notice below says it once, in plain words.
				m.status = "Stopped"
			} else {
				m.addBlock("notice", "Mr. Code", errorStyle.Render("Stopped: "+friendlyError(msg.err)))
				m.status = "Error"
			}
			if failure := strings.ToLower(msg.err.Error()); strings.Contains(failure, "http 401") || strings.Contains(failure, "unauthorized") {
				m.apiStatus = "Authentication failed · /connect"
			}
		} else {
			m.status = "Ready"
			if !msg.shell {
				m.apiStatus = "Connected"
			}
		}
		if msg.taskStatus != "" {
			m.status = msg.taskStatus
			title := "Work"
			if strings.HasSuffix(msg.taskStatus, waitsForYes) {
				title = "Plan"
				m.draftReady = true
				if card, err := m.buildSpecCard(); err == nil {
					// The card opens under the reply, which stays in sight.
					// While the owner is typing it waits, so no key they meant
					// for their message answers it.
					m.specCard = &card
					m.specReview = m.input.Value() == ""
					m.specSelfOpened = time.Now()
					m.specChoice = 0
					m.approvalOffset = 0
				}
			}
			// Work ends with one notice of its own, below.
			if !m.planReviewOpen() && (!m.working || title == "Plan") {
				m.addBlock("notice", title, msg.taskStatus)
			}
		}
		// After a No, what the owner wrote instead goes now.
		sendNow := m.sendNow || errors.Is(msg.err, errDeclined)
		m.sendNow = false
		if drafts := m.takeWaiting(); len(drafts) > 0 && (msg.err == nil || sendNow) && !m.planReviewOpen() {
			// The turn ended before they were read: they are sent next.
			m.queued = append(drafts, m.queued...)
		} else if drafts = m.backToPhone(drafts); len(drafts) > 0 {
			if draft := m.input.Value(); draft != "" {
				drafts = append(drafts, draft)
			}
			m.input.SetValue(strings.Join(drafts, "\n"))
			m.input.CursorEnd()
			m.status = "Your words are back in the box · Enter sends"
		}
		m.steer = nil
		// Continue from the proof board unless the owner must make a decision.
		if msg.board.SpecID != "" {
			m.board = msg.board
			if !msg.shell {
				m.sessionPlan = msg.board.SpecID
			}
		}
		if msg.board.Closed {
			// Proven at 100%: the plan is filed with its proof and no longer
			// owns the project.
			m.sessionPlan, m.blueprintLocked = "", false
		}
		follows := false
		if msg.err == nil && msg.turn.NeedsOwner {
			// A spending pause opens the limit list, in talk as in work.
			m.spendMenu()
		}
		if msg.err == nil {
			switch {
			case !m.working:
			case msg.board.Closed:
				m.addBlock("notice", "Plan finished", provenLine(m.board.Proven))
			case msg.board.SpecID != "" && !msg.board.Pending:
				m.addBlock("notice", "Your judgment", "Every check passed. "+m.board.Summary())
			case msg.turn.NeedsOwner:
				m.addBlock("notice", "Waiting for you", "Mr. Code stopped at the message above. Answer it, or /work goes on.")
			default:
				m.addBlock("notice", "Stopped", m.board.Summary()+" · /work goes on")
			}
		} else if m.working && errors.Is(msg.err, errRevisedPlan) {
			card, waiting := m.waitingBegin()
			_, planWaits := m.waitingPlan()
			switch {
			case waiting && card.Kind == "design":
				m.addBlock("notice", "Waiting for you", "The "+card.Kind+" changes: its card says what and why. What is built stays.")
			case !planWaits && m.planOutdated():
				follows = len(m.queued) == 0 // what the owner wrote meanwhile goes first, and carries the same note
				m.addBlock("notice", "The plan comes first", "The design changed, so Mr. Code revises the plan now. It waits for your yes; what is built stays.")
			case msg.board.SpecID != "" && !msg.board.Pending:
				m.addBlock("notice", "One more step before it is finished", "The last look found something to fix. The plan card says what. To leave it as it is, type /close.")
			default:
				m.addBlock("notice", "Waiting for you", "The change to the plan is on its card. Yes goes on with it; to go on with the plan as it was, set it aside there.")
			}
		} else if m.working && errors.Is(msg.err, errNotLookedAt) {
			_, why, _ := strings.Cut(friendlyError(msg.err), ": ")
			m.addBlock("notice", "Not finished yet", "Every check passed, and "+why+".")
		} else if m.working && errors.Is(msg.err, errDeclined) {
			m.addBlock("notice", "Stopped", "You said no to a step ("+msg.err.Error()+") · say what to do instead, or /work goes on")
		} else if m.working && errors.Is(msg.err, errOpenCheck) {
			m.addBlock("notice", "Stopped", "Nothing failed. "+m.board.Summary()+" · /work goes on")
		} else if m.working && errors.Is(msg.err, errNoProgress) {
			m.addBlock("notice", "Stopped", "The same checks failed again: "+firstLineOf(friendlyError(msg.err))+" · say how to go on, or /work tries again")
		} else if m.working && !errors.Is(msg.err, context.Canceled) {
			m.addBlock("notice", "Stopped", friendlyError(msg.err)+" · /work goes on")
		}
		// A revised plan the model sent opens the plan card, in work as in talk.
		if msg.err == nil || errors.Is(msg.err, errRevisedPlan) {
			if card, waiting := m.waitingDraft(); waiting && m.blueprintLocked && !m.specReview && string(card.blueprint) != m.cardLeft {
				m.specCard, m.draftReady, m.specReview, m.approvalOffset = &card, true, true, 0
				// The reply that explains it stays in sight above the card.
				m.specSelfOpened = time.Now()
			}
		}
		// A turn that ended is never still working, whatever ended it.
		worked := m.working
		m.working = false
		if m.reviewAfterTurn {
			m.reviewAfterTurn = false
			if card, waiting := m.waitingDraft(); waiting && msg.err == nil {
				m.specCard, m.draftReady, m.specReview, m.approvalOffset = &card, true, true, 0
				// The reply that explains it stays in sight above the card.
				m.specSelfOpened = time.Now()
				m.addBlock("notice", "Your plan waits", "Nothing is built before you approve it. Here it is: approve it, or write what to change.")
			}
		} else if msg.err == nil && !worked && !msg.shell && !m.planReviewOpen() && !m.workAfterTurn && m.asideAfterTurn.what == "" && len(msg.turn.Messages) > 0 && strings.TrimSpace(msg.turn.AssistantText) == "" {
			// A turn never ends in silence.
			m.addBlock("notice", "Mr. Code", "This step ended without a reply. Nothing is running now: say continue, or write what you want next.")
		}
		if agreed := m.asideAfterTurn; agreed.what != "" {
			m.asideAfterTurn = agreedAside{}
			if msg.err == nil {
				note := m.runAside(agreed)
				if len(m.queued) == 0 {
					if cmd := m.goOnFrom(note); cmd != nil {
						return m, tea.Batch(next, cmd)
					}
				}
			}
		}
		switch {
		case errors.Is(msg.err, context.Canceled):
		case m.specCard != nil && m.draftReady && string(m.specCard.blueprint) != m.cardLeft:
			m.alert(strings.ToLower(m.specCard.waits()) + " waits for your approval")
		case msg.err == nil && msg.turn.NeedsOwner:
			m.alert("your decision is needed")
		case !worked && msg.err == nil:
			// A reply in a chat is not work that finished.
		case msg.err != nil && !worked:
			m.alert("the reply stopped")
		case msg.board.Closed:
			m.alert("the plan is proven and closed")
		default:
			m.alert("the work stopped")
		}
		if m.workAfterTurn {
			m.workAfterTurn = false
			// The model started the work because the owner asked; it runs
			// before anything queued, and never after a stop or a failure.
			if msg.err == nil {
				if cmd := m.startWork(""); cmd != nil {
					queued := m.queued
					m.queued = nil
					for _, text := range queued {
						m.queueEnter(text)
					}
					return m, tea.Batch(next, cmd)
				}
			}
		}
		if follows && !m.planReviewOpen() {
			if cmd := m.goOn(followDesign); cmd != nil {
				return m, tea.Batch(next, cmd)
			}
		}
		if (msg.err == nil || sendNow) && !m.planReviewOpen() {
			if cmd := m.sendQueued(); cmd != nil {
				return m, tea.Batch(next, cmd)
			}
		}
		return m, next

	case tea.KeyMsg:
		m.focused = true
		m.initTabs()
		// A ready spec card answers before anything else, so a stray key cannot
		// slip past the one decision the owner has to make.
		// Only a number answers; a letter begins a message.
		if m.planReviewOpen() && !m.cardWriting && msg.Type == tea.KeyRunes {
			if answer := len(msg.Runes) == 1 && msg.Runes[0] >= '1' && int(msg.Runes[0]-'1') < len(m.planChoices()); !answer {
				m.leaveCard()
			}
		}
		if m.planReviewOpen() {
			if !m.specSelfOpened.IsZero() && time.Since(m.specSelfOpened) < cardGrace {
				return m, nil
			}
			if cmd, taken := m.cardWordsKey(msg); taken {
				return m, cmd
			}
			switch msg.String() {
			case "pgup", "pgdown":
				delta := m.specPageSize()
				if msg.Type == tea.KeyPgUp {
					delta = -delta
				}
				m.approvalOffset = max(0, m.approvalOffset+delta)
				return m, nil

			case "up", "shift+tab":
				m.specChoice = max(0, m.specChoice-1)
				return m, nil
			case "down", "tab":
				m.specChoice = min(len(m.planChoices())-1, m.specChoice+1)
				return m, nil
			}
			key := msg.String()
			if n := int(key[0] - '1'); len(key) == 1 && n >= 0 && n < len(m.planChoices()) {
				m.specChoice, key = n, "enter"
			}
			switch key {
			case "enter":
				cmd, open := m.answerPlan(m.cardWords())
				if !open {
					m.closeCardWords()
				}
				return m, cmd
			case "esc":
				m.leaveCard()
				return m, nil
			}
			return m, nil
		}
		if m.menu != nil && m.pending == nil {
			return m, m.updateMenu(msg)
		}
		// Shift+Tab steps through the permission modes, as in other agents.
		if msg.Type == tea.KeyShiftTab && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 && !m.showCommands {
			next := map[string]string{"": "edits", "edits": "auto", "auto": "trusted", "trusted": "ask"}[m.permissionMode]
			m.handleAuto([]string{"/permissions", next})
			return m, nil
		}
		if m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			if msg.Type == tea.KeyCtrlO || (msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == '\x0f') {
				m.navigateActivity(0)
				return m, nil
			}
			switch msg.String() {
			case "ctrl+up":
				m.navigateActivity(-1)
				return m, nil
			case "ctrl+down":
				m.navigateActivity(1)
				return m, nil
			}
			if msg.Type == tea.KeyF2 && !m.busy {
				return m, m.cycleModel(true)
			}
		}
		// Ctrl+G hands the draft to the owner's own editor, the habit from every
		// other terminal tool.
		// Copy without the mouse: Option+C takes the dragged lines, or the last
		// reply when nothing is selected.
		if msg.Alt && msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == 'c' {
			if m.sel.active || m.sel.completed {
				m.copySelection()
			} else {
				m.copyLastResponse()
			}
			return m, nil
		}
		if msg.Type == tea.KeyCtrlG && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			return m, m.openInEditor()
		}
		if msg.Type == tea.KeyCtrlP && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 && m.input.Value() == "" {
			m.input.SetValue("/")
			m.input.CursorEnd()
			m.updateCommandPicker()
			return m, nil
		}
		if msg.Type == tea.KeyCtrlR && !(m.busy && m.modelRetry != "" && m.retryNow != nil) {
			m.transcriptScrolled = false
			m.refreshTranscript()
			return m, nil
		}
		if (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown) && m.input.Value() == "" && !m.showCommands && m.menu == nil && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 && !m.planReviewOpen() {
			// Not every terminal passes PgUp/PgDn on: with nothing typed, the
			// arrows scroll an open card too.
			if m.scrollCard(msg.Type == tea.KeyUp, 1) {
				return m, nil
			}
		}
		if (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown) && (!m.busy || m.showCommands) && m.connectionStep == 0 && m.modelPickerStage == 0 && m.pending == nil && (m.showCommands || m.inputEdge(msg.Type == tea.KeyUp)) {
			if m.showCommands {
				if msg.Type == tea.KeyUp {
					m.commandIndex = max(0, m.commandIndex-1)
				} else {
					count := len(m.commandMatches)
					if len(m.fileMatches) > 0 {
						count = len(m.fileMatches)
					}
					m.commandIndex = min(count-1, m.commandIndex+1)
				}
			} else {
				m.promptHistory(msg.Type == tea.KeyUp)
			}
			return m, nil
		}
		if msg.Type == tea.KeyTab && m.showCommands && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			// Tab takes the highlighted one into the box; Enter sends.
			if len(m.fileMatches) > 0 {
				m.input.SetValue("@" + m.fileMatches[m.commandIndex] + " ")
			} else {
				m.input.SetValue("/" + m.commandMatches[m.commandIndex].Name + " ")
			}
			m.input.CursorEnd()
			m.updateCommandPicker()
			return m, nil
		}
		if msg.Type == tea.KeyTab && m.busy && !m.working && len(m.waiting) > 0 && m.orchestraRole != "Coder" && !m.showCommands && m.pending == nil && m.cancelTurn != nil {
			// The owner wants it read now: the step stops, the message goes.
			m.sendNow = true
			m.cancelTurn()
			m.status = "Stopping this step · your message goes now"
			return m, nil
		}
		if msg.Type == tea.KeyCtrlR && m.busy && m.modelRetry != "" && m.retryNow != nil {
			select {
			case m.retryNow <- struct{}{}:
			default:
			}
			m.modelRetry, m.status = "", "Trying again now · Esc cancels"
			return m, nil
		}
		if msg.Type == tea.KeyCtrlB && m.busy && m.project != nil && m.project.CommandRunning() && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			if m.project.ToBackground() {
				m.status = "The command goes on in the background · /shells"
			}
			return m, nil
		}
		if msg.Type == tea.KeyUp && m.busy && m.input.Value() == "" && !m.showCommands && m.pending == nil {
			if text, ok := m.takeBack(); ok {
				m.input.SetValue(text)
				m.input.CursorEnd()
				m.status = "Your message is back to change · Enter sends it again"
				return m, nil
			}
		}
		if msg.Type == tea.KeyTab && m.busy && len(m.queued) > 0 {
			next := m.queued[0]
			m.queued = m.queued[1:]
			if !m.passOn(next) {
				m.queued = append([]string{next}, m.queued...)
			}
			return m, nil
		}
		if msg.Type == tea.KeyCtrlC && m.cancelRequested {
			m.stopLanes()
			return m, tea.Quit
		}
		if !m.busy && m.laneWait() && (msg.Type == tea.KeyEsc || msg.Type == tea.KeyCtrlC) {
			m.stopLanes()
			m.addBlock("notice", "Stopped", "The background work was stopped. Its task is not proven.")
			return m, nil
		}
		if msg.Type == tea.KeyCtrlC && m.busy && m.cancelTurn != nil {
			m.cancelTurn()
			m.cancelRequested = true
			m.status = "Cancelling · Ctrl+C exits"
			m.keepCardWords()
			if m.pending != nil {
				// A question or a key waits on reply, a step on answer.
				if m.pending.reply != nil {
					m.pending.reply <- ""
					m.pending = nil
					m.questionInput.Reset()
					return m, waitApproval(m.approvalQueue)
				}
				m.pending.answer <- false
				m.pending = nil
				return m, func() tea.Msg { return approvalDoneMsg{} }
			}
			return m, nil
		}
		if m.modelPickerStage != 0 && m.pending == nil {
			return m, m.updateModelPicker(msg)
		}
		if m.connectionStep > 0 {
			switch msg.String() {
			case "ctrl+b":
				if m.connectionStep == 3 && m.connectionDraft.BaseURL == openRouterURL {
					openPage(openRouterKeys)
				}
				return m, nil
			case "esc", "ctrl+c":
				return m, m.cancelConnection()
			case "enter":
				value := strings.TrimSpace(m.connectionInput.Value())
				switch m.connectionStep {
				case 1:
					if _, cloud := cloudHelp[m.connectionKind]; cloud {
						if value == "" {
							return m, nil
						}
						value = cloudAddress(m.connectionKind, value)
					} else if value == "" {
						value = m.connectionInput.Placeholder
					}
					m.connectionDraft.BaseURL = value
					m.connectionInput.Reset()
					m.connectionInput.Placeholder = ""
					if strings.TrimRight(value, "/") == m.baseURL {
						m.connectionInput.SetValue(m.modelName)
					}
					m.connectionInput.CursorEnd()
				case 2:
					m.connectionDraft.Model = value
					// Without a model named, the list opens once connected.
					m.catalogAfterConnect = value == ""
					if m.connectionDraft.APIKey != "" && value != "" {
						// The key was given before the model was asked for.
						check := m.checkConnection(m.connectionDraft, true)
						m.connectionDraft, m.connectionStep = openai.Config{}, 0
						m.connectionInput.Reset()
						return m, tea.Batch(m.input.Focus(), check)
					}
					m.connectionInput.Reset()
					m.connectionInput.EchoMode = textinput.EchoPassword
				case 3:
					if value == "" {
						value = providerEnvKey(m.connectionDraft.BaseURL)
					}
					if value == "" && strings.TrimRight(m.connectionDraft.BaseURL, "/") == m.baseURL {
						value = m.apiKey
					}
					if value == "" {
						value = m.keptKey(m.connectionDraft.BaseURL).Key
					}
					m.connectionDraft.APIKey = value
					check := m.checkConnection(m.connectionDraft, true)
					m.connectionDraft = openai.Config{}
					m.connectionStep = 0
					m.connectionInput.Reset()
					return m, tea.Batch(m.input.Focus(), check)
				}
				m.connectionStep++
				return m, nil
			}
		}
		if m.pending != nil {
			if time.Since(m.pending.opened) < cardGrace {
				key := msg.String()
				// On a question, letters are the owner's answer being typed;
				// only Enter waits.
				letters := m.pending.reply == nil && (msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace)
				if letters && (m.input.Value() != "" || !strings.Contains("yYaAnNsS1234", key)) {
					// The card opened in the middle of a message: what is typed
					// goes on into the message until the typing stops.
					m.pending.opened = time.Now()
					m.status = "A card opened · your words stay in the box · stop typing, then answer it"
					var cmd tea.Cmd
					m.input, cmd = m.input.Update(msg)
					return m, cmd
				}
				if key == "enter" || letters {
					m.status = "A card just opened · read it, then answer"
					return m, nil
				}
			}
			if m.pending.reply != nil && msg.Type != tea.KeyPgUp && msg.Type != tea.KeyPgDown {
				switch msg.Type {
				case tea.KeyUp, tea.KeyShiftTab:
					m.pending.choice = max(0, m.pending.choice-1)
					return m, nil
				case tea.KeyDown, tea.KeyTab:
					m.pending.choice = max(0, min(len(m.pending.options)-1, m.pending.choice+1))
					return m, nil
				case tea.KeyEnter, tea.KeyEsc:
					answer := ""
					if msg.Type == tea.KeyEnter {
						answer = m.pending.ownerAnswer(m.questionInput.Value())
					} else if words := strings.TrimSpace(m.questionInput.Value()); words != "" && m.questionInput.EchoMode == textinput.EchoNormal {
						// Left without answering: the words are not lost.
						m.input.SetValue(strings.TrimSpace(m.input.Value() + "\n" + words))
					}
					asked := m.pending
					asked.reply <- answer
					m.pending = nil
					m.questionInput.Reset()
					m.status = "Continuing"
					return m, m.goOnAfter(asked, answer)
				default:
					var cmd tea.Cmd
					m.questionInput, cmd = m.questionInput.Update(msg)
					return m, cmd
				}
			}
			if cmd, taken := m.cardWordsKey(msg); taken {
				return m, cmd
			}
			switch msg.String() {
			case "pgup":
				m.approvalOffset = max(0, m.approvalOffset-max(1, m.height/2-2))
				return m, nil
			case "pgdown":
				m.approvalOffset += max(1, m.height/2-3)
				return m, nil
			case "up", "k", "shift+tab":
				m.pending.highlighted()
				m.pending.choice = max(0, m.pending.choice-1)
				return m, nil
			case "down", "j", "tab":
				m.pending.highlighted()
				m.pending.choice = min(len(m.pending.approvalChoices())-1, m.pending.choice+1)
				return m, nil
			}
			key := msg.String()
			// 1–4 pick the numbered answer, as in other agents.
			if n := int(key[0] - '1'); len(key) == 1 && n >= 0 && n < len(m.pending.approvalChoices()) {
				m.pending.highlighted()
				m.pending.choice = n
				key = "enter"
			}
			if key == "enter" {
				// Enter takes the highlighted answer, as in other agents. A
				// step that cannot be undone starts on Decline.
				key = map[string]string{"allow": "y", "session": "s", "always": "a", "decline": "n"}[m.pending.highlighted()]
			}
			if m.pending.tool == "read folder" && (key == "y" || key == "Y") {
				key = "s"
			}
			var said tea.Cmd
			if msg.Type == tea.KeyEnter {
				// The words go first, so Main has them when the answer lets it on.
				words := m.cardWords()
				m.closeCardWords()
				said = m.sayWords(words)
			}
			switch key {
			case "y", "Y":
				m.pending.answer <- true
				m.pending = nil
				return m, withWords(func() tea.Msg { return approvalDoneMsg{approved: true} }, said)
			case "s", "S":
				return m, withWords(m.applySessionAllow(), said)
			case "a", "A":
				return m, withWords(m.applyAlwaysAllow(), said)
			case "n", "N", "esc", "ctrl+c":
				m.keepCardWords()
				if (msg.String() == "esc" || msg.String() == "ctrl+c") && m.cancelTurn != nil {
					m.cancelTurn()
					m.cancelRequested = true
				}
				m.pending.answer <- false
				m.pending = nil
				m.status = "Denied"
				return m, withWords(func() tea.Msg { return approvalDoneMsg{} }, said)
			}
			return m, nil
		}
		if m.showCommands {
			switch msg.String() {
			case "up":
				if m.commandIndex > 0 {
					m.commandIndex--
				}
				return m, nil
			case "down":
				if m.commandIndex+1 < len(m.commandMatches) {
					m.commandIndex++
				}
				return m, nil
			case "pgup":
				m.commandIndex = max(0, m.commandIndex-max(1, (m.height-9)/2))
				return m, nil
			case "pgdown":
				m.commandIndex = min(len(m.commandMatches)-1, m.commandIndex+max(1, (m.height-9)/2))
				return m, nil
			case "esc":
				m.showCommands = false
				m.input.Reset()
				return m, nil
			case "tab":
				if len(m.commandMatches) > 0 {
					m.input.SetValue("/" + m.commandMatches[m.commandIndex].Name + " ")
					m.input.CursorEnd()
					m.showCommands = false
				}
				return m, nil
			}
		}
		// An open card takes Esc and paging first, so closing it never
		// stops the work.
		if m.side != nil {
			if cmd, taken := m.sideKey(msg.String()); taken {
				return m, cmd
			}
		}
		if m.infoCard != nil {
			switch msg.String() {
			case "esc":
				m.infoCard = nil
				return m, nil
			case "pgup":
				m.infoCard.offset = max(0, m.infoCard.offset-max(1, m.height/2-4))
				return m, nil
			case "pgdown":
				m.infoCard.offset += max(1, m.height/2-4)
				return m, nil

			case "left", "right":
				if m.infoCard.tabbed && m.input.Value() == "" {
					step := 1
					if msg.String() == "left" {
						step = -1
					}
					m.openInfo(m.infoCard.tab + step)
					return m, nil
				}
			case "enter":
				m.infoCard = nil
			}
		}
		if m.selectionKeys(msg) {
			return m, nil
		}
		if cmd, taken := m.ownKeys(msg); taken {
			return m, cmd
		}
		switch msg.String() {
		case "esc", "ctrl+c":
			if msg.String() == "esc" && m.foldOpened() {
				return m, nil
			}
			if m.busy {
				if m.cancelTurn != nil {
					m.cancelTurn()
				}
				m.cancelRequested = true
				m.status = "Cancelling · Ctrl+C exits"
				return m, nil
			}
			if msg.String() == "ctrl+c" {
				// As in other terminal agents: the first press clears the
				// draft or asks; a second press within a moment exits.
				if m.input.Value() != "" {
					m.input.Reset()
					return m, nil
				}
				if time.Since(m.lastCtrlC) < 2*time.Second {
					return m, tea.Quit
				}
				m.lastCtrlC = time.Now()
				m.status = "Press Ctrl+C again to exit"
				return m, nil
			}
			now := time.Now()
			if now.Sub(m.lastEsc) < 500*time.Millisecond {
				m.lastEsc = time.Time{}
				m.addBlock("notice", "Rewind", "Use /rewind chat or /rewind code. Files unchanged by Esc Esc.")
				return m, nil
			}
			m.lastEsc = now
			m.status = "Esc again to rewind"
			return m, nil
		case "ctrl+v":
			if data := clipboardImage(); data != nil {
				m.addImage(data, "pasted")
				return m, nil
			}
		case "ctrl+end", "end":
			// End moves in the typed text; with nothing typed and the chat
			// scrolled up, it goes back to the bottom.
			if msg.String() == "end" && (!m.transcriptScrolled || m.input.Value() != "") {
				break
			}
			m.followOutput()
			return m, nil
		case "ctrl+l":
			m.followOutput()
			if !m.inline {
				return m, tea.ClearScreen
			}
			return m, nil
		case "pgup", "pgdown":
			if m.showCommands && m.modelPickerStage == 0 && m.connectionStep == 0 {
				page := max(1, (m.height-9)/2)
				count := len(m.commandMatches)
				if len(m.fileMatches) > 0 {
					count = len(m.fileMatches)
				}
				if msg.String() == "pgup" {
					m.commandIndex = max(0, m.commandIndex-page)
				} else {
					m.commandIndex = min(count-1, m.commandIndex+page)
				}
				return m, nil
			}
			m.viewport = m.transcriptViewport(m.panel())
			var c tea.Cmd
			m.viewport, c = m.viewport.Update(msg)
			m.transcriptScrolled = !m.viewport.AtBottom()
			return m, c
		case "ctrl+j":
			m.input.InsertString("\n")
			m.updateCommandPicker()
			return m, nil
		case "enter":
			for i := len(m.blocks) - 1; i >= 0 && strings.TrimSpace(m.input.Value()) == ""; i-- {
				if m.blocks[i].kind == "tool" && !m.blocks[i].open {
					m.blocks[i].open = true
					m.refreshTranscript()
					return m, nil
				}
			}
			if m.showCommands && len(m.fileMatches) > 0 {
				// The file goes into the message, which is still being written.
				m.input.SetValue("@" + m.fileMatches[m.commandIndex] + " ")
				m.input.CursorEnd()
				m.updateCommandPicker()
				return m, nil
			} else if m.showCommands && len(m.commandMatches) > 0 {
				m.input.SetValue("/" + m.commandMatches[m.commandIndex].Name)
			}
			text := strings.TrimSpace(m.input.Value())
			if text == "" {
				return m, nil
			}
			m.input.Reset()
			m.showCommands = false
			if isMCPAdd(text) {
				// A pasted install line can hold a key: history keeps the line
				// without it (mcpAdd does the same for a folded paste's file).
				m.saveHistory(hideInstallSecrets(text))
			} else {
				m.saveHistory(text)
			}
			return m.submitLine(text)
		}
	}
	var c tea.Cmd
	if m.connectionStep > 0 {
		m.connectionInput, c = m.connectionInput.Update(msg)
		return m, c
	}
	if key, ok := msg.(tea.KeyMsg); ok && key.Paste {
		pasted := string(key.Runes)
		if path := pastedImagePath(pasted); path != "" {
			if data, err := os.ReadFile(path); err == nil && m.addImage(data, filepath.Base(path)) {
				return m, nil
			}
		} else if strings.TrimSpace(pasted) == "" {
			if data := clipboardImage(); data != nil {
				m.addImage(data, "pasted")
				return m, nil
			}
		}
		if folded := m.foldPaste(string(key.Runes)); folded != string(key.Runes) {
			m.input.InsertString(folded)
			m.updateCommandPicker()
			return m, nil
		}
	}
	// A command typed while a message waits for a model is not part of it.
	if key, ok := msg.(tea.KeyMsg); ok && m.unsent != "" && m.input.Value() == m.unsent && strings.HasPrefix(string(key.Runes), "/") {
		m.input.Reset()
	}
	before := m.input.Value()
	m.input, c = m.input.Update(msg)
	if m.input.Value() != before {
		m.updateCommandPicker()
	}
	return m, c
}
func (m *model) handleEvent(e uiEvent) {
	if e.kind != "thinking" {
		// Anything else the model does ends its thinking.
		if n := len(m.blocks); n > 0 && m.blocks[n-1].toolName == "thinking" && m.blocks[n-1].toolState == "Running" {
			m.blocks[n-1].toolState, m.blocks[n-1].ended = "Done", time.Now()
		}
	}
	beside := m.beside(e)
	if beside {
		switch e.kind {
		case "recovery":
			if strings.Contains(e.text, "did not take the image") {
				m.addBlock("notice", "Picture not read", e.text)
			}
			logEvent("asked again", e.text, nil)
			return
		case "response", "retry", "step":
			return
		}
	}
	switch e.kind {
	case "read":
		m.messageRead()
	case "response":
		m.streamBlock = 0
		m.modelRetry = ""
		if !strings.HasPrefix(m.status, "Reworking") {
			m.status = "Waiting for model · Esc cancels"
		}
	case "retry":
		m.modelRetry = e.text
		m.status = "Waiting to retry · Esc cancels"
	case "mrcode":
		m.streamBlock = 0
		m.addBlock("notice", "Mr. Code", e.text)
	case "step":
		m.status = "Running · " + ansi.Truncate(firstLineOf(e.text), 100, "…") + " · Esc stops"
	case "recovery":
		// The reply stays as the owner saw it; the next one starts fresh. Why
		// goes in the log; a picture that was left out is for the owner.
		m.streamBlock = 0
		if strings.Contains(e.text, "did not take the image") {
			m.addBlock("notice", "Picture not read", e.text)
		}
		logEvent("asked again", e.text, nil)
		m.status = "Continuing · Esc stops"
	case "thinking":
		// The model's reasoning, folded like a tool step: one line while it
		// thinks, the whole text when opened.
		if n := len(m.blocks); n > 0 && m.blocks[n-1].toolName == "thinking" && m.blocks[n-1].toolState == "Running" {
			m.blocks[n-1].body += plainText(e.text)
			m.drawEnd()
			return
		} else {
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: "Thinking", toolName: "thinking", toolState: "Running", body: plainText(e.text), at: time.Now(), started: time.Now()})
			m.streamBlock = 0
		}
		m.refreshTranscript()
		return
	case "summary":
		m.streamBlock = 0
		// The servers note may be in what was summarized: it is given again.
		discussing := strings.Contains(m.serversSaid, inDiscussion)
		m.serversSaid = ""
		if m.busy && !m.reviewing && m.steer != nil {
			if note := m.serversNote(discussing, !m.headless); note != "" {
				select {
				case m.steer <- note:
				default:
					m.serversSaid = "" // The next turn gives it.
				}
			}
		}
		m.addBlock("notice", "Mr. Code summarized", "Earlier messages were summarized. Every message is still saved.")
	case "reset":
		// The connection dropped mid-reply: the retry replaces the partial
		// reply in place, so the owner never reads the same answer twice.
		if m.streamBlock > 0 && m.streamBlock <= len(m.blocks) {
			m.blocks[m.streamBlock-1].body = ""
			m.refreshTranscript()
		}
		m.status = "Reconnecting · Esc stops"
	case "text":
		m.modelRetry = ""
		// The first words of a reply are how the model understood the request.
		// Pin them in the header, so the owner can correct a wrong reading before
		// any file is touched.
		if !m.readingCaptured {
			m.readingBuffer += e.text
			if at := strings.IndexAny(m.readingBuffer, ".\n"); at > 0 {
				line := strings.TrimSpace(m.readingBuffer[:at])
				if objective, ok := strings.CutPrefix(line, "Understanding:"); ok {
					m.reading = strings.TrimSpace(objective)
				}
				m.readingCaptured = true
				m.readingBuffer = ""
			} else if len(m.readingBuffer) > 240 {
				m.readingCaptured = true
				m.readingBuffer = ""
			}
		}
		if m.streamBy != e.call.Role {
			m.streamBlock, m.streamBy = 0, e.call.Role
		}
		if m.streamBlock == 0 {
			title := "Mr. Code"
			if m.coderModel != "" || m.orchestraRole != "" {
				role, model := "Main", m.modelName
				if e.call.Role != "" { // only a Coder's words come live
					role, model = e.call.Role, e.call.Model
				}
				title = role + " · " + ansi.Strip(model)
			}
			if m.reviewing {
				title = "Review"
				if m.reviewModel != "" {
					title += " · " + m.reviewModel
				}
			}
			m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: title, open: true, at: time.Now()})
			m.streamBlock = len(m.blocks)
			m.drawn = drawnChat{}
		}
		m.blocks[m.streamBlock-1].body += plainText(e.text)
		m.apiStatus = "Connected"
		m.status = "Writing · Esc cancels"
		m.drawEnd()
		return
	case "tool":
		m.modelRetry = ""
		m.streamBlock = 0
		toolTitle := m.mcpDisplay(e.call.Name)
		if _, isMCP := m.mcpLabels[e.call.Name]; !isMCP {
			// Readable: the command or the file, never the raw arguments.
			toolTitle = m.shortPaths(stepTitle(e.call.Name, e.call.Arguments))
		}
		block := transcriptBlock{kind: "tool", title: toolTitle, toolID: e.call.ID, toolName: e.call.Name, detail: toolDetail(e.call.Name, e.call.Arguments), toolState: "Running", beside: beside, at: time.Now(), started: time.Now()}
		if m.coderModel != "" || len(m.judgeModels) > 0 || m.orchestraRole != "" || e.call.Role != "" {
			m.stepBy(e.call)
			role, model := cmp.Or(m.orchestraRole, "Main"), cmp.Or(m.orchestraModel, m.modelName)
			if e.call.Role == ownName { // no model runs Mr. Code's checks
				role, model = e.call.Role, "no model"
			}
			block.title = role + " · " + toolTitle
			block.actor = role + " · " + ansi.Strip(model) + "\nFolder " + ansi.Strip(m.root)
		}
		m.blocks = append(m.blocks, block)
		m.apiStatus = "Connected"
		if !beside {
			m.status = "Running " + m.mcpDisplay(e.call.Name)
		}
	case "output", "result":
		i := len(m.blocks) - 1
		for i >= 0 {
			block := m.blocks[i]
			if block.kind == "tool" && block.toolState == "Running" && (e.kind == "output" || block.toolID == e.call.ID) {
				break
			}
			i--
		}
		if i < 0 {
			if e.kind == "output" {
				return
			}
			i = len(m.blocks)
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: m.mcpDisplay(e.call.Name), toolID: e.call.ID, toolName: e.call.Name, detail: toolDetail(e.call.Name, e.call.Arguments)})
		}
		block := &m.blocks[i]
		block.body = plainText(displayToolResult(e.text))
		if e.kind == "output" && i >= m.chatEnd() {
			m.drawEnd()
			return
		}
		if e.kind == "result" {
			block.toolState = "Done"
			block.ended = time.Now()
			// The exact command and its exit code, kept so the step can be
			// opened later and checked rather than trusted.
			if e.call.Name == "run_command" {
				if cmd, ok := commandFromArgs(e.call.Arguments); ok {
					note := exitNote(e.text)
					if e.failed {
						note = "failed"
					}
					block.detail = "$ " + cmd + "  " + note
				}
			}
			if e.failed || strings.HasPrefix(e.text, "ERROR:") {
				block.toolState = "Failed"
			}
			var fresh struct{ Note string }
			if e.call.Name == "fresh_start" && !e.failed && json.Unmarshal(e.call.Arguments, &fresh) == nil {
				m.addBlock("notice", "Fresh context requested", "Mr. Code wants to start fresh with this note:\n"+strings.TrimSpace(fresh.Note)+"\n\n/fresh goes ahead with it, /fresh <note> with yours. The current session stays on disk.")
			}
			if !beside {
				m.status = "Waiting for model · Esc cancels"
				// Steps run at once: the model is asked when the last one ends.
				for _, b := range m.blocks {
					if b.kind == "tool" && b.toolState == "Running" && !b.beside {
						m.status = "Running " + m.mcpDisplay(b.toolName)
					}
				}
			}
		}
	}
	m.refreshTranscript()
}

// costInfo returns the session cost string and whether it is an estimate.
// Uses the provider-reported cost when available, otherwise estimates from the
// model's published per-million-token prices.

func (m *model) addBlock(kind, title, body string) {
	if m.cardMode && kind == "notice" {
		m.showCard(title, body)
		return
	}
	m.blocks = append(m.blocks, transcriptBlock{kind: kind, title: title, body: body, open: true, at: time.Now()})
	m.refreshTranscript()
}

func wrapANSI(s string, width int) string {
	if width < 1 {
		width = 1
	}
	return ansi.Hardwrap(ansi.Wrap(strings.ReplaceAll(s, "\t", "    "), width, ""), width, true)
}
func (m *model) updateCommandPicker() {
	v := m.input.Value()
	m.showCommands = false
	m.commandMatches = nil
	m.fileMatches = nil
	if strings.Contains(v, " ") || strings.Contains(v, "\n") {
		return
	}
	if strings.HasPrefix(v, "/") {
		query := strings.ToLower(strings.TrimPrefix(v, "/"))
		for _, c := range slashCommands {
			if strings.HasPrefix(c.Name, query) {
				m.commandMatches = append(m.commandMatches, c)
			}
		}
		if len(m.commandMatches) == 0 {
			for _, command := range slashCommands {
				if strings.Contains(strings.ToLower(command.Description), query) {
					m.commandMatches = append(m.commandMatches, command)
				}
			}
		}
		m.showCommands = len(m.commandMatches) > 0
	} else if strings.HasPrefix(v, "@") {
		query := strings.ToLower(strings.TrimPrefix(v, "@"))
		entries, _ := os.ReadDir(m.root)
		for _, e := range entries {
			if len(m.fileMatches) >= 20 {
				break
			}
			if strings.Contains(strings.ToLower(e.Name()), query) {
				m.fileMatches = append(m.fileMatches, e.Name())
			}
		}
		m.showCommands = len(m.fileMatches) > 0
	}
	m.commandIndex = 0
}
func friendlyError(err error) string {
	if errors.Is(err, context.Canceled) {
		return "Stopped. Nothing was lost."
	}
	if errors.Is(err, agent.ErrModelContext) {
		return "The model ran out of room even after shortening the conversation. Use /model to choose one that can hold more. Saved work stays available."
	}
	if errors.Is(err, agent.ErrEmptyModelReply) {
		return "The model sent no reply after retrying. Try again or choose another model with /model."
	}
	s := err.Error()
	if strings.Contains(s, "provider stopped before completing the response: length") {
		return "The model hit its reply length limit before finishing. Ask for a shorter part or try another model."
	}
	l := strings.ToLower(s)
	if strings.Contains(s, "HTTP 401") || strings.Contains(l, "unauthorized") {
		return "Authentication failed. Check provider endpoint and API key; the key is not shown."
	}
	if strings.Contains(s, "HTTP 404") {
		hint := "Model or endpoint not found. Check the provider's exact model ID and base URL."
		if _, said, ok := providerSaid(s); ok {
			return hint + " The provider said: " + strings.TrimRight(said, ".") + "."
		}
		return hint
	}
	if strings.Contains(s, "HTTP 429") {
		return "The provider's usage or rate limit was reached. Wait and retry, or choose another model with /model."
	}
	if strings.Contains(s, "HTTP 402") {
		return "The provider requires credits for this request. Check your balance or choose another model with /model."
	}
	if strings.Contains(l, "no such file or directory") || strings.Contains(l, "lstat ") {
		return "That file or folder was not found. Check its name or list the project folder to see the available paths."
	}
	if strings.Contains(l, "outside the open project") || strings.Contains(l, "symlink escapes project root") {
		return "That path leads outside the open project. Name the other folder by its full path, and Mr. Code asks you before it goes there."
	}
	if code, said, ok := providerSaid(s); ok {
		return fmt.Sprintf("The provider refused the request (HTTP %d): %s.", code, said)
	}
	return s
}

var accountNamed = regexp.MustCompile(`account '[^']*'`)

// providerSaid is the provider's own words in an HTTP error, without the JSON
// around them or the account details it carries.
func providerSaid(s string) (int, string, bool) {
	i := strings.Index(s, "provider returned HTTP ")
	if i < 0 {
		return 0, "", false
	}
	var code int
	if _, err := fmt.Sscanf(s[i+len("provider returned HTTP "):], "%d", &code); err != nil {
		return 0, "", false
	}
	type body struct {
		Error struct {
			Message  string
			Metadata struct{ Raw string }
		}
		Message string // Bedrock says it without a wrapper
		Detail  any    // NVIDIA too, by this name
	}
	var outer body
	if j := strings.Index(s[i:], "{"); j < 0 || json.Unmarshal([]byte(s[i+j:]), &outer) != nil {
		return 0, "", false
	}
	detail, _ := outer.Detail.(string)
	detail = accountNamed.ReplaceAllString(detail, "your account")
	said := cmp.Or(outer.Error.Message, outer.Message, detail)
	// A router passes the model host's answer on as text inside its own.
	var inner body
	if json.Unmarshal([]byte(outer.Error.Metadata.Raw), &inner) == nil && inner.Error.Message != "" {
		said = inner.Error.Message
	} else if raw := strings.TrimSpace(outer.Error.Metadata.Raw); raw != "" && !strings.HasPrefix(raw, "{") {
		said = raw
	}
	said = strings.TrimRight(strings.TrimSpace(said), ".")
	return code, said, said != ""
}

// clampLines guarantees no rendered line exceeds width (display cells),
// protecting against wide-glyph (CJK) overflow from wrapping.
func clampLines(s string, width int) string {
	if width < 1 {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if lipgloss.Width(l) > width {
			lines[i] = ansi.Truncate(l, width, "")
		}
	}
	return strings.Join(lines, "\n")
}

// spread places left and right at opposite ends of a width-wide line, then
// guarantees the result never exceeds width (safe with wide glyphs).
func spread(left, right string, width int) string {
	lw, rw := lipgloss.Width(left), lipgloss.Width(right)
	// When the two sides cannot both fit, shorten the right side to its own
	// budget first, so the line ends on a whole word rather than mid-glyph.
	if lw+rw+1 >= width {
		room := max(1, width-lw-3)
		right = ansi.Truncate(right, room, "…")
		rw = lipgloss.Width(right)
	}
	var line string
	if lw+rw+1 < width {
		line = left + strings.Repeat(" ", width-lw-rw) + right
	} else {
		line = left + "  " + right
	}
	return ansi.Truncate(line, width, "…")
}

// money reads like a price: "$0.42", "$12.30", and "<$0.01" for less.
func money(v float64) string {
	if v < 0.005 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", v)
}

// submitLine runs one line as Enter does: a command, a side question, a
// shell line or a message. The phone sends its lines here too.
func (m *model) submitLine(text string) (*model, tea.Cmd) {
	next, cmd := m.runCommand(text)
	if isMCPAdd(text) {
		// Also when the add waits or is refused, a folded paste keeps
		// no key.
		m.hidePastedKeys(text)
	}
	if next != nil {
		if next.unsent != "" && next.input.Value() == "" {
			next.input.SetValue(next.unsent)
			next.input.CursorEnd()
		}
		return next, cmd
	}
	m.unsent = ""
	if m.side != nil && !strings.HasPrefix(text, "!") {
		return m, m.askSide(text)
	}
	if strings.HasPrefix(text, "!") {
		return m, m.queueEnter(text)
	}
	if m.noModel() {
		m.unsent = text
		m.input.SetValue(text)
		m.input.CursorEnd()
		if m.switching {
			m.status = "Connecting · press Enter again in a moment"
			return m, nil
		}
		// Say it where the owner is looking. A status line alone leaves a
		// first-time user staring at nothing when a request does not send.
		if m.baseURL == openRouterURL && m.apiKey == "" {
			m.status = "OpenRouter needs an API key before sending"
			m.addBlock("notice", "Connect first", "Your message is ready and waiting in the box.\n\nOpenRouter needs a key before it can answer. Press Ctrl+B to open the page where you create one, paste it below, then press Enter to send your message.")
			return m, m.startConnection("openrouter", true)
		}
		m.status = "Use /connect and choose a model with /model"
		m.addBlock("notice", "No model connected", "Your message is ready and waiting in the box.\n\nMr. Code needs a model before it can answer:\n  /connect openrouter   an OpenRouter key\n  /connect openai       an OpenAI key\n  /connect anthropic    an Anthropic key\n  /connect ollama       models already on this machine\n\nThen choose one with /model and press Enter to send.")
		return m, nil
	}
	return m, m.queueEnter(text)
}
