# Mr. Code build phases

Each phase produces a working whole. No phase hands over fragments. Phase N+1 starts only when Phase N's tests pass. Nothing pushed until all phases complete.

---

## Phase 1: Security & Safety (5.5 tasks)

### 1.1 macOS sandbox
- Implement Seatbelt profile in `sandbox_darwin.go`
- Block writes outside project + allowed dirs
- Block reads of secret files (.env, keys, credentials)
- `run_command` must pass through the sandbox

### 1.2 Linux sandbox  
- bubblewrap with `--unshare-net` (remove `--share-net`)
- Landlock fallback if bwrap not installed
- Show warning in footer when network isolation is unavailable

### 1.3 Windows sandbox
- Restricted process token in `sandbox_windows.go`
- Show warning in footer: "file isolation limited on Windows"

### 1.4 Network control point
- Small HTTP proxy inside Mr. Code
- All outbound web requests route through it
- Ask owner before reaching each new domain
- "Always" saves to approval rules

### 1.5 Secret file filtering
- Block reads of paths matching: `.env`, `*secret*`, `*credential*`, `*key*`, `*token*`
- `search_files` skips these files
- `read_file` refuses to open them
- Tool result says "blocked: protected file"

### 1.6 Trust per folder
- First time opening a project: show what it wants to load
- List: instruction files, MCP servers, hooks, skills
- Ask once: trust / don't trust / inspect
- Save answer per project

### 1.7 Owner rules system
- Rules stored as JSON: `{allow, ask, deny}` per tool and path pattern
- `Allow Always` from approval saves a rule
- Combined commands (`&&`, `;`, pipes) split and each part checked
- Denied tools hidden from model tool list
- `/rules` command to view/edit rules

### 1.8 Headless mode proper approval
- Remove auto-approve from `--exec`
- In headless: deny by default unless a rule allows
- Return exit code 2 for refused steps
- `--trusted` flag enables auto-approve

### 1.9 Model risk marking
- Add `risk` field to ToolCall
- Model can mark tool as `risky`; forces approval even if rule allows
- Risk reason shown in approval dialog

### 1.10 Wire sandbox into run_command
- Call `sandboxCommand(cmd)` from `project.go:runCommand` before execution
- Currently zero call sites — dead code
- macOS: Seatbelt profile via `sandbox-exec`
- Linux: bubblewrap with `--unshare-net` (not `--share-net`)
- Windows: restricted process token

### 1.11 Fix evidence freshness — writing checks must credit
- Bug: `runCommand` leaves `evidence.Workspace = ""` if command changed files
- Then `job.evaluate` marks it "workspace match unknown" → never passes
- Fix: record post-run workspace hash, not pre/post comparison
- Also: exact string match on command is too strict — trailing space breaks credit

### 1.12 Fix README safety claims
- README says "Secret files are out of reach… network goes through control point"
- Binary doesn't enforce either (sandbox dead, no proxy)
- `/permissions` is already honest — make README match
- Remove false claims until Phase 1 builds them

### 1.13 Remove leftover test artifacts
- Delete `calc.go`, `calc_test.go` from repo root (no `func main`, breaks `go build`)
- Remove `farewell()` from `main.go` and `TestFarewell` (exist only for each other)
- Update AGENTS.md: replace `python3 -m py_compile` with `gofmt -l . && go vet ./... && go test ./...`

### Acceptance checks
- `go build ./...` from repo root passes (no calc.go)
- `mrcode --exec="touch /etc/test"` → blocked
- `mrcode --exec="cat .env"` → blocked
- Opening new project folder → trust dialog appears
- `[A]` in approval saves a rule; next time auto-approved
- `mrcode --exec="rm file"` → denied (exit 2)
- `mrcode --trusted --exec="rm file"` → allowed
- A write command that passes checks also satisfies obligations
- README makes no sandbox claim unless sandbox is active

---

## Phase 2: Missing Tools (3 tasks)

### 2.1 `find_files` tool
- Search by glob pattern: `*.go`, `**/*_test.go`
- Optionally respect `.gitignore`
- Return relative paths, limit 500 results

### 2.2 `web_fetch` tool  
- Fetch a URL, return text/markdown
- Route through network control point
- Limit response size to 1MB
- `web_search` variant: search via OpenRouter or configured search provider

### 2.3 `ask_owner` tool
- Model calls `ask_owner(question)` → shows question in TUI
- Owner types answer or dismisses
- Answer returned as tool result
- In headless mode: returns "unavailable, proceed with best judgment"

### 2.4 `todo_list` tool
- Model calls `todo_list(items...)` → shows items in TUI
- Tied to blueprint tasks when one exists
- Items displayed as checklist below composer
- `/todo` command to view current list

### 2.5 `batch_read` tool
- Model passes multiple file paths
- All read in parallel, results combined
- Keeps bulky results out of conversation (G4)
- Limit: 10 files per batch, 100KB each

### 2.6 `fresh_start` as model tool
- Model calls `fresh_start(note)` to start fresh context
- Old session saved, new one starts with note + blueprint

### 2.7 @file#20-45 line ranges
- Parse `#20-45` suffix in `@` file mentions
- `read_file` tool supports `offset` and `limit` params
- Display: `▾ read_file  path=auth.ts  lines=20-45`

### 2.8 Snapshot on shell commands  
- Before each `run_command`: snapshot dirty files via git
- After command: record new changes
- Hidden git repository per project in Store
- Turn markers for `/rewind`

### 2.9 Fix project_map to be a ranked map
- Currently: `git grep` for declaration keywords (func/class/def/struct etc)
- DESIGN G3: "ranked map of the whole project within a size budget"
- Build from actual definitions/references using language server when available
- Fall back to regex-based declaration extraction if no LSP
- Rank by: declaration count, reference count, proximity to current file

### 2.10 Judge boundedness
- Add 30-second timeout per judge turn
- Judges only trigger in `/work` mode (not discuss/plan/review)
- Per-judge context limit (48KB)
- Track per-judge cost separately (not one global number)
- `Team.Stop` → cancel context, not just callback

### Acceptance checks
- `find_files("*.go")` → returns matching files
- `web_fetch("https://example.com")` → returns page text
- `ask_owner("Continue?")` → shows dialog, returns answer
- `batch_read(["a.go","b.go"])` → combined results
- `@src/auth.ts#20-45` → reads lines 20-45
- `run_command` snapshots before + after

---

## Phase 3: Lifecycle Commands (2 tasks)

### 3.1 `mrcode doctor`
- Check: folders and permissions
- Check: provider sign-in (ping /models)
- Check: sandbox available on this system
- Check: git installed
- Check: language servers found (gopls, pyright, typescript)
- Check: terminal capabilities (true color, mouse, clipboard)
- Report each with ✓ / ✗ / ⚠

### 3.2 `mrcode uninstall`
- Remove binary from install location
- Offer to keep/remove sessions and settings
- `--dry-run` flag to preview
- Uninstall script for each platform

### 3.3 Windows install.ps1
- Download zip from GitHub releases
- SHA-256 checksum verification
- Extract to `$HOME\.local\bin\mrcode.exe`
- PATH instructions
- Same update flag support as install.sh

### 3.4 `mrcode -r` session picker
- Launch flag that opens session picker instead of -c
- Same UI as `/sessions` in TUI
- Supports `mrcode -r latest` for most recent

### 3.5 Settings vs data separation
- Settings: `~/.config/mrcode/` (provider.json, config)
- Data: `~/.local/share/mrcode/` (sessions, snapshots, jobs, logs)
- Migrate existing users automatically

### Acceptance checks
- `mrcode doctor` → shows system status
- `mrcode uninstall --dry-run` → shows what would be removed
- `mrcode -r` → opens session picker
- Data in `~/.local/share/mrcode/`, settings in `~/.config/mrcode/`

---

## Phase 4: Missing Commands (3 tasks)

### 4.1 `/btw <question>`
- Side question using session context + current model
- Answer shown in dialog, not added to conversation
- `/btw` indicator in footer while running
- `/copy` copies the btw answer

### 4.2 `/fork` and `/rename`
- `/fork <name>`: create new session from current
- Original session preserved, new one active
- `/rename <name>`: name current session
- Names stored in session metadata

### 4.3 `/goal <condition>`
- Team judges whether condition is met
- `/goal "all tests pass and checkout works end to end"`
- Work continues until condition met or owner stops
- Status shown in footer

### 4.4 `/memory`
- `/memory show`: display current memory file
- `/memory add <entry>`: owner manually adds
- `/memory approve <id>`: approve a model-proposed entry
- Model proposals from `ask_owner` tool

### 4.5 `/tui <mode>`
- `/tui fullscreen`: switch to alt-screen (default)
- `/tui scrollback`: switch to inline/native scrollback
- Persists preference

### 4.6 `/theme <name>`
- Predefined themes: dark, light, monokai, solarized
- Switch theme colors for all UI elements
- Persist choice

### 4.8 Wire road state machine
- Call `j.advance()` when owner approves plan (`/lock draft`)
- Call `j.advance(roadBuild)` when `/work` starts
- Call `j.advance(roadVerify)` when all checks pass
- Assign `m.jobStep` in turnDoneMsg handler so status line shows road step
- Save road step to disk via `saveJobStep()`

### 4.9 Missing DESIGN commands
- `/blueprint`: show current blueprint status
- `/export`: alias for `/handoff`
- `/settings`: show/change settings

### Acceptance checks
- `/btw "why did the test fail"` → shows answer in dialog
- `/fork experiment` → new session, old one preserved
- `/memory add "use go 1.23"` → saved to memory file
- `/tui scrollback` → switches to inline mode
- `/theme monokai` → colors change

---

## Phase 5: Multi-language + Performance (2 tasks)

### 5.1 Language server support
- Auto-detect language: `.py` → pyright, `.ts/.tsx` → tsserver, `.rs` → rust-analyzer
- Start server on first navigation request
- `go_navigation` tool renamed to `lsp_navigation`
- Diagnostics shown for current file

### 5.2 Folder-level instruction files
- When work reaches subfolder, load its AGENTS.md
- Cascade: root → subfolder → sub-subfolder
- Each loaded only when model accesses that directory
- Design §5.5 pattern from Gemini/Claude Code

### 5.3 Transcript disk-backed rendering
- For sessions > 500 blocks: flush to disk
- Only recent 500 blocks kept in memory
- Viewport loads from disk on scroll
- Flat memory for long sessions (DESIGN E2)

### Acceptance checks
- Python project → pyright starts on first `.py` read
- Subfolder AGENTS.md loaded when model reads files there
- 1000-block session → memory under 100MB

---

## Phase 6: TUI Polish (2 tasks)

### 6.1 Copy/paste in fullscreen mode
- Shift+drag or Option+drag bypasses mouse capture → terminal handles selection
- `/copy` copies last response (already done)
- Ctrl+Shift+C opens copy mode for current viewport
- Paste: detect large pastes, show as `[Pasted ~N lines]` with expand key

### 6.2 Syntax highlighting for all languages
- Python: keywords, strings, comments
- TypeScript/JavaScript: keywords, strings, template literals
- Rust: keywords, strings, lifetimes, macros
- Shell: commands, strings, comments
- JSON/YAML: keys, values, strings
- Markdown: headers, bold, italic, code, links

### 6.3 Live judge display
- Judge `say` events shown as inline blocks during turns
- Judge `stop` events interrupt work immediately (not after round)
- Judge models shown in status line when active
- Team panel below transcript showing active members

### 6.4 Command palette (Ctrl+P)
- Opens overlay with all actions
- Search/filter
- Keyboard navigation
- Same actions as slash commands but discoverable

### 6.5 Model switch key fix
- Ctrl+L → switch model/team (per DESIGN)
- Ctrl+R → redraw/refresh screen (was Ctrl+L)
- F2 → cycle models (stays)
- Fix collision in code

### 6.6 Update() function consolidation
- Move each command handler out of Update() switch into its own file
- Each command's body next to the job it serves (HIM rule)
- Target: Update() under 300 lines (currently 935+)

### 6.7 AGENTS.md verification fix
- Replace `python3 -m py_compile` with Go checks
- Remove non-existent references (regulator.py, _quantize, knowledge.json)

### Acceptance checks
- Shift+drag in fullscreen selects text for copy
- Large paste shows collapsed preview, Enter expands
- Python code in responses has colored keywords
- Judge say/stop events appear in transcript during turns
- Ctrl+P opens command palette
- Ctrl+L opens model picker

---

## Build order

| Phase | Name | Can ship independently? |
|---|---|---|
| 1 | Security & Safety | Yes — must ship |
| 2 | Missing Tools | Yes |
| 3 | Lifecycle Commands | Yes |
| 4 | Missing Commands | Yes |
| 5 | Multi-language + Performance | Yes |
| 6 | TUI Polish | Yes |

No commit, no push until all phases complete and tested.
