# Mr. Code build phases

Each phase produces a working whole. No phase hands over fragments. Phase N+1 starts only when Phase N's acceptance checks pass against the real binary in a real terminal.

## What exists (v0.1.5)

A single-model terminal coding agent in Go with: provider connection, model picker, 7 tools, session persistence, blueprint lock/unlock, evidence recording, file undo, MCP, skills, install/update/uninstall. The agent loop has a Drive mode skeleton: `a.Drive`, `a.Progress`, `a.RecordExecution`, repeated-batch detection, `NEEDS_OWNER:` detection. The fragmentation: `/proof` and `/tasks` call the same `commandEvidence` function from different TUI paths; the road states (Understand→Investigate→Agree→Build→Verify→Close) do not exist as code; job state is scattered across `objective` files, `job.lock`, `session-job` JSON, and `blueprint.md`.

## Phase 1: The driver — Mr. Code owns the job

**Goal:** One source of job state. One evaluator of evidence. The road states exist in code. The agent loop drives toward evidence-verified completion.

### 1.1 Create `job.go` — single job record
- `type job struct` with: id, objective, plan version (blueprint hash), current road step, obligations (locked checks from blueprint), evidence (command results), decisions recorded, owner decisions pending
- `func (m *model) readJob() (job, error)` — reads the single job record from disk, reconciles with current blueprint
- `func (j *job) evaluate() jobStatus` — one function that scores all obligations against evidence, returns passed/pending/failed/blocked with the next action
- Remove `taskPlan`, `taskCheck`, `jobProof` types from tasks.go — fold into job.go
- Keep `lockedChecks()` — it parses blueprint markdown into obligations
- Keep `recordExecution()` — it persists command results to disk
- Keep `commandEvidence()` but move it to job.go as a method on job

### 1.2 Single evaluator — one answer to "what still needs proving"
- `/proof` and `/tasks` call the same `job.evaluate()` function
- Remove the separate `taskProgress` callback — use `job.evaluate()` in the agent loop's Progress callback
- The TUI `addBlock("notice", "Proof", ...)` becomes `addBlock("notice", "Job", ...)` showing road step + obligation status

### 1.3 Road states in code
- `const (roadUnderstand, roadInvestigate, roadAgree, roadBuild, roadVerify, roadClose)` 
- `func (j *job) advance(from, to roadStep) error` — validates state transitions, requires evidence for certain transitions (e.g. Agree→Build needs locked blueprint, Build→Verify needs completed obligations, Verify→Close needs all checks passed)
- Road step visible in the status line and `/context`

### Acceptance checks for Phase 1
- `python3 -m py_compile` all engine files — no new errors
- `go build ./...` — compiles
- `go test ./...` — existing tests pass
- Start mr-code in a project with a locked blueprint, run `/work`, verify road step transitions appear in status line
- `/proof` shows the same evaluation as the agent loop's progress
- Job persists across session restart (`mrcode -c`)

## Phase 2: The team — live judging

### 2.1 Multi-model agent
- `type team struct` with worker model and judge models
- Judges receive the same blueprint + instructions as a streaming read-only observer
- `stop(reason)` implemented: judge sends a stop signal, worker cancels current tool, reason displayed in the room
- `say(text)` implemented: judge adds observation to the transcript

### 2.2 The room
- All team members visible in the TUI
- Worker: "qwen-coder (working) ▸ reads auth.ts"
- Judge: "deepseek (judge) ■ stop: this hardcodes the timeout; the design says it comes from settings"
- Owner sees everything live

### 2.3 Relevance routing
- Worker selected by model fit for the current road step
- Judges are any other connected models
- `/model` switches team members, not just one model
- AUTO label in status line when team is active

## Phase 3: Helpers + platform completeness

### 3.1 Helpers (subagents)
- `helper(task)` — fresh context, blueprint, read or write access
- Own workspace copy on own git branch
- Results merged by the driver, not by the helper

### 3.2 Platform
- Linux sandbox (bubblewrap/Landlock)
- Windows restricted process
- SSH/tmux hardening
- Image paste, tabs, themes

### 3.3 Extensions
- MCP tools enable/disable per project
- Skill activation at runtime
- Import from Claude Code/Codex/OpenCode

