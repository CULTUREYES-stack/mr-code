# Mr. Code — complete build plan

Each phase produces a working whole. Phase N+1 starts only when Phase N passes. No commit, no push, no install until ALL phases complete.

---

## Phase 1: Fix what's broken (8 tasks)

### 1.1 Evidence credit for mutating checks
- `runCommand` records post-run workspace hash (already fixed earlier but reverted by Claude Code)
- Obligation matching: trim whitespace on both sides before string equality
- Acceptance: `go test ./internal/tools -run TestCommandProof` passes with a writing command

### 1.2 Mid-turn steering
- Messages typed while busy go to `m.steer` channel (not just `m.queued`)
- Agent loop already drains `a.Steer` between tool calls
- Tab key sends queued messages immediately as steer
- Enter queues, Tab steers
- Acceptance: type a message while model runs, press Tab, model sees it before the turn ends

### 1.3 @file picker — wire Enter to insert
- When `@` is typed and fileMatches shown, Enter inserts the selected path into input
- Support `@file#20-45` line range syntax in the picker
- `read_file` tool already supports offset/limit params
- Acceptance: type `@main.go#10-20`, Enter, the file is attached with line range

### 1.4 Update check — don't stall startup
- Run update check in a goroutine, not synchronously
- Cache TTL: 24 hours (not 10 minutes)
- Add `MRCODE_NO_UPDATE=1` env var to skip entirely
- Acceptance: `mrcode` starts instantly, update appears in welcome when check completes

### 1.5 Judges run asynchronously
- `judgeRound` already spawns goroutines but `wg.Wait()` blocks `OnRoundComplete`
- Remove `wg.Wait()` — let judges run in background
- Worker continues without waiting
- Acceptance: judge events appear after worker continues, not before

### 1.6 Remove fake stubs or make them real
- `/rename`: persist session name to disk, show in `/sessions` picker
- `/tui`: persist mode preference to disk, apply on next launch
- `fresh_start` tool: actually reset context (clear messages, save old session, start new)
- `todo_list` tool: persist items, show in TUI panel below composer
- Acceptance: each stub is either removed or does what it claims

### 1.7 Esc-Esc rewind
- First Esc: cancel current turn (already works)
- Second Esc when idle: open rewind menu (files + conversation)
- `/rewind` already exists — make Esc Esc trigger it
- Acceptance: press Esc twice when idle, rewind menu appears

### 1.8 Linux bwrap — bind project directory
- Add `--bind <project-root> <project-root>` to bwrap args
- Without this, commands fail inside the namespace
- Acceptance: `mrcode --trusted --exec="ls"` works on Linux with bwrap installed

---

## Phase 2: Safety layer (7 tasks)

### 2.1 macOS sandbox — project-scoped writes
- Seatbelt profile: allow writes only to project root + /tmp
- Remove `file-write*` to entire home directory
- Opt-in via `--sandbox` flag (not env var)
- Acceptance: `mrcode --sandbox --exec="touch /tmp/test"` works, `touch ~/test` blocked

### 2.2 Owner rules engine
- Rules stored as JSON: `{tool, pattern, action: allow|ask|deny}`
- `[A]` in approval saves a rule
- `/rules` shows active rules
- `/rules add <tool> <pattern> <action>` and `/rules remove`
- Acceptance: approve a command with [A], next identical command is auto-approved

### 2.3 Combined command splitting
- Split `&&`, `;`, `|` into parts
- Each part checked against rules separately
- Deny if any part is denied
- Acceptance: `go test && curl evil.com` — go test approved, curl denied

### 2.4 Denied tools hidden from model
- When a rule denies a tool, remove it from `Tools.Specs()` sent to provider
- Acceptance: denied tool never appears in model's tool list

### 2.5 Hooks system
- `.mrcode/hooks/before` and `.mrcode/hooks/after` scripts
- Run before and after each tool execution
- Hook output shown in transcript
- Hook exit code: 0=allow, 1=block, other=warn
- Acceptance: a before hook that exits 1 blocks the tool call

### 2.6 Trust per folder dialog
- First time opening a project: show instruction files, MCP servers, hooks
- Ask: trust / don't trust / inspect
- Save answer to `<stateDir>/trusted`
- Acceptance: opening a new folder shows the dialog, trust is remembered

### 2.7 Secret file filtering for run_command
- Block `cat .env`, `cat credentials`, etc in run_command
- Parse the command string for secret file references
- Acceptance: `run_command("cat .env")` returns "blocked: protected file"

---

## Phase 3: Missing tools and commands (7 tasks)

### 3.1 Git hand
- New tool: `git` with actions: status, diff, add, commit, branch, checkout, push, pull
- Each action asks approval (except status/diff which are free)
- Acceptance: model can `git commit -m "fix"` with approval

### 3.2 Web search
- New tool: `web_search` using configured search provider
- Route through network control point
- Acceptance: `web_search("golang generics")` returns results

### 3.3 Headless completeness
- `mrcode run "task"` — single turn, print result
- `mrcode -p "task"` — pipe input, print result
- `--json` emits event stream (one JSON object per line)
- Exit codes: 0=done, 1=failed, 2=refused, 3=stopped
- Acceptance: `mrcode run "hello" --json` outputs events, exit code matches

### 3.4 Settings/data XDG separation
- Settings: `~/.config/mrcode/` (provider.json, rules.json)
- Data: `~/.local/share/mrcode/` (sessions, snapshots, jobs, logs, blueprint)
- Auto-migrate existing users
- Acceptance: data in `.local/share`, settings in `.config`

### 3.5 Disk-backed transcript scrollback
- When >500 blocks: flush oldest 100 to disk
- On scroll past current blocks: load from disk transparently
- Acceptance: 1000-block session scrolls through all content, memory stays flat

### 3.6 npm/Homebrew distribution
- `package.json` with postinstall that downloads the right binary
- Homebrew tap formula
- Acceptance: `npm i -g mrcode` and `brew install mrcode` work

### 3.7 Import from other agents
- `mrcode import` CLI command
- Reads CLAUDE.md, .claude/settings.json, .codex/config.toml, opencode.json
- Shows what it found, asks which to import
- Acceptance: `mrcode import` shows found settings, imports selected ones

---

## Phase 4: UI/UX (7 tasks)

### 4.1 Mouse — release for text selection
- In fullscreen mode: Shift+drag or Option+drag releases mouse capture
- Terminal handles native selection
- `/copy` still works for last response
- Acceptance: Shift+drag selects text in fullscreen mode

### 4.2 Clean copy output
- Remove `│` bar prefixes from copied text
- Remove approval box padding from copied text
- `/copy` outputs clean text without UI decorations
- Acceptance: `/copy` output is clean when pasted elsewhere

### 4.3 Diff on edit rows
- After `edit_file` or `write_file`: show `[+N -M]` in the tool row
- Click to expand the diff
- Acceptance: tool row shows `▾ edit_file main.go · Done · [+3 -1]`

### 4.4 Team panel in status line
- Show active judges: `3 models · 1 judge (deepseek)`
- Show worker status: `qwen-coder (working)`
- Acceptance: status line shows team composition when judges active

### 4.5 Queued messages visual
- Show queued messages below composer with `▹` prefix
- "Tab: steer now" hint when queue non-empty
- Acceptance: type message while busy, see it queued with Tab hint

### 4.6 Synchronized output
- Add `\x1b[?2026h` before rendering, `\x1b[?2026l` after
- Prevents flicker on terminals that support it
- Acceptance: no flicker during streaming on supported terminals

### 4.7 Welcome screen improvements
- Show saved session entry point (`mrcode -r` hint)
- Show project instruction files found
- Show MCP servers discovered
- Show update status without blocking startup
- Acceptance: welcome screen shows all project context at a glance

---

## Phase 5: Polish and hardening (5 tasks)

### 5.1 Syntax highlighting — all languages
- `highlightCode` currently always uses Go highlighter
- Wire Python, TypeScript, Rust, Shell, JSON, Markdown branches
- Detect language from file extension in tool output
- Acceptance: Python code in responses has colored keywords

### 5.2 LSP — real multi-language support
- gopls: already works
- pyright: use `pyright --verbose` or `pyright-langserver`
- tsserver: use `typescript-language-server --stdio`
- rust-analyzer: use `rust-analyzer` with LSP protocol
- Fall back gracefully if server not installed
- Acceptance: `.py` file navigation works with pyright installed

### 5.3 Project map — ranked, size-budgeted
- Build from actual definitions + references using LSP when available
- Fall back to regex-based extraction
- Rank by: declaration count, reference count, proximity
- Respect size budget (configurable, default 8KB)
- Acceptance: `project_map` returns ranked map within size budget

### 5.4 Update rollback
- Keep previous binary in `~/.local/bin/mrcode.old`
- If new binary fails smoke test, restore old one
- Acceptance: if update fails, old binary is restored automatically

### 5.5 Doctor — full diagnostics
- Check: folders, permissions, provider ping, sandbox, git, LSP servers, terminal capabilities
- Report each with ✓ / ✗ / ⚠
- Acceptance: `mrcode doctor` shows full system status

---

## Build order

| Phase | Tasks | Can ship? |
|---|---|---|
| 1. Fix broken | 8 | Yes — but safety claims still false |
| 2. Safety | 7 | Yes — safety claims become true |
| 3. Tools + Commands | 7 | Yes — complete feature set |
| 4. UI/UX | 7 | Yes — daily-use quality |
| 5. Polish | 5 | Yes — ship-ready |

No commit, no push, no install until ALL 34 tasks complete and tested.