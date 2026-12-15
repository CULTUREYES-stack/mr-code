# Mr. Code

### Terminal coding agent with locked blueprints, multi-model teams, and mandatory verification gates.

[![Stars](https://img.shields.io/github/stars/CULTUREYES-stack/mr-code?style=social)](https://github.com/CULTUREYES-stack/mr-code/stargazers)
[![Release](https://img.shields.io/github/v/release/CULTUREYES-stack/mr-code)](https://github.com/CULTUREYES-stack/mr-code/releases)
[![License](https://img.shields.io/badge/license-PolyForm%20Noncommercial-blue)](LICENSE)

**Plan → Lock Blueprint → Team Execution → Hard Proof.** A terminal coding agent built with engineering sign-off discipline.

> Stop letting coding agents guess in parallel and call broken code "done." Mr. Code locks one source-of-truth blueprint and enforces hard step-by-step proof before sign-off.

**Keep the project decisions when you change models.** Mr. Code is a source-available terminal coding agent for macOS, Linux, and Windows (free for noncommercial use). Bring a hosted or local model, lock the requirements for your project, and pick up the work from a saved session.

[Releases](https://github.com/CULTUREYES-stack/mr-code/releases) · [User guide](docs/usage.md) · [Issues](https://github.com/CULTUREYES-stack/mr-code/issues) · [PolyForm Noncommercial 1.0.0](LICENSE)

> If Mr. Code helps you, a **star** or a quick **comment/issue** means a lot — it's how other people find it.

- **Lock the blueprint.** `/lock` snapshots project requirements, design, and tasks. Coding and review get the same snapshot and project instructions.
- **Choose the model for the job.** Use a tool-capable model for coding. Set a second model for `/review` when you want an independent read-only check against the blueprint, Git diff, and recorded command results.
- **See what changed and what ran.** Inspect the diff and exit codes, undo any step that changed files (edits and commands alike), or resume a local session after stopping a turn.
- **Bring your tools.** Discover existing skills and MCP servers, then choose what to activate or connect.

## Install or update

Release archives cover **macOS, Linux, and Windows** on **arm64 and x64**. The installers verify the published SHA-256 checksum and check that the executable starts before replacing it.

**macOS and Linux** · Requires `curl`, `tar`, and `sha256sum` or `shasum`.

```sh
installer=$(curl -fsSL https://raw.githubusercontent.com/CULTUREYES-stack/mr-code/main/scripts/install.sh) &&
  sh -c "$installer"
```

The default location is `~/.local/bin/mrcode`. Follow the installer’s PATH instructions if `mrcode` is unavailable. Run `mrcode update` from outside Mr. Code. If an older version does not recognize that command, repeat the install command.

**Windows** · Run in PowerShell and close Mr. Code before updating.

```powershell
$installer = Invoke-RestMethod 'https://raw.githubusercontent.com/CULTUREYES-stack/mr-code/main/scripts/install.ps1'
& ([ScriptBlock]::Create($installer))
```

The default location is `$HOME\.local\bin\mrcode.exe`. Add its directory to your user PATH and open a new terminal if needed. Repeat the PowerShell command to update.

Run `mrcode --version` to verify the installed binary. On startup, Mr. Code offers newer stable releases. Use `/update install` on macOS or Linux, or `/update later` to dismiss the offer for the current session. On Windows, `/update` shows the installation instructions. You can also use `/update` to check immediately. Updates preserve saved sessions, provider settings, credentials, and project files. Set `MRCODE_INSTALL_DIR` for a custom directory or `MRCODE_VERSION` to install a particular release. You can inspect the installers in [scripts](scripts) before running them.

Use `/doctor` to review setup, saved-chat storage, and instruction files. `/doctor organize` asks Mr. Code for a cleanup proposal; it does not change files. `/instructions` shows shared and project rules. It offers to remove one from a list and asks Yes or No first. `/resume` lists this project's chats by name, newest first; Enter opens one. **Remove a chat…** at the end of the list asks Remove or Keep first. The chat, its draft, and its link to a project plan are removed together; project files and the project blueprint remain. Removal cannot be undone.

## Connect a model

1. Run `mrcode` from your project directory and enter `/model`.
2. Choose OpenRouter, OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, Ollama, or a custom OpenAI-compatible endpoint. OpenRouter opens its public catalog first and prompts for an API key when you select a model. Ollama uses its local catalog. OpenAI and Anthropic accept their provider keys in the masked field or from `OPENAI_API_KEY` and `ANTHROPIC_API_KEY`.
3. Search by model name or ID, then select a model with streaming tool-call support. The picker shows input and output prices per million tokens when the provider reports them.
4. Use `/remember` to store a key in your operating system credential store. To replace a key, run `/connect openrouter`, `/connect openai`, `/connect responses`, or `/connect anthropic`. The project keeps its selected provider and model across launches.

Mr. Code is free to use. Hosted model providers bill usage separately. Model requests send relevant project context and conversation to the selected endpoint. Choose a local Ollama model if you want that traffic to stay on your machine.

## Try it on a project

```text
/lock
/work
/diff
/proof
/model review YOUR-REVIEW-MODEL-ID
/review
```

`/lock` snapshots `REQUIREMENTS.md`, `DESIGN.md`, and `TASKS.md`. For a single file, use `/lock path/to/blueprint.md`. `/review` uses the configured review model on the active provider. Use `/model review default` to use your coding model for both. Switching provider endpoints or protocols clears the review selection.

New here? [Find your way](docs/usage.md#find-your-way) shows where everything is: modes, permissions, plans and approvals.

Mr. Code opens in a full-screen terminal view and restores your shell when you exit. Type `/` to browse commands. Use PgUp/PgDn to scroll, Ctrl+L to redraw and jump to the latest output, and Ctrl+O to expand tool output. Esc cancels a turn. Use `/quit` to exit, or press Ctrl+C again if cancellation stalls. Relaunch with `mrcode -c` to resume, or pass `--inline` for native scrollback.

Commands typed while work runs (`/state`, `/proof`, `/help`, `/settings` and the like) open in their own card without stopping the work; Esc closes the card. Successful reads, searches, and project scans are grouped in the chat. The current command, failures, approvals, and checks have their own rows. Click an activity row to expand it, or select it with Ctrl+Up/Ctrl+Down and press Ctrl+O. `/activity` opens a list to choose how much detail to show.

Describe the work in chat and Mr. Code can propose a blueprint or ask a clarifying question. `/plan` still opens the same planner. A small order (move, delete, fix a line, run something) is simply done. The plan opens in its own card under the response; click **Plan ready** or type `/plan review` to reopen it. Page through the draft with PgUp/PgDn, then pick an answer: start and be asked before each change, start with file changes allowed for the session, or keep talking (Esc).

`/work` uses the locked tasks, scopes, and checks to drive the whole project. If an attempt fails, Mr. Code changes its instructions using the recorded result. It finishes when every check passes on the current files. Each task gets two tries; a task that still fails is set aside and the work moves on, and the final proof runs every check together, so the whole project, not one task, decides when the plan is proven. Use `/stop` or Esc to pause and `/work` to continue. Chat requests that make changes use the same rules.

Use `/model <id>` to choose the worker and `/advisor <id>` to add a read-only model from the same provider. Advisors suggest what to try after a failed action. The worker follows the blueprint, and its locked checks determine completion. `/team` shows the roles, and `/advisor off` removes the advisors. The project remembers its choices.

Open `/team` to pick models for Main, Coder, and advisors. Use `/specialist <role>` to open the picker for a new specialty. `/orchestra <coder-model-id>`, `/advisor <model-id>`, and `/specialist <role> <model-id>` also accept model IDs directly. Main is the only model needed by default. It can ask an advisor or delegate a locked task on demand. Mr. Code asks before sending work to a different model that has not been assigned to that role.

For delegated work, the Coder edits through the existing project tools and reports when it is ready. Mr. Code runs the exact locked check. A failed check returns to Main for another attempt. The same task list and proof record carry across sessions. `/team status` prints the assignments, and `/orchestra off` returns editing to Main by default.

During a team run, the terminal shows the current role, tool activity, handoffs, and verification results. Model waits and locked checks continue until they finish, return an error, or you stop the run with `Esc`. A provider disconnection is reported with the retry reason. Recovery uses the actual error and current proof.


## Configuration

| Setting | Purpose |
| --- | --- |
| `MR_CODE_BASE_URL` | Chat Completions API base URL. Defaults to OpenAI for a new project. |
| `MR_CODE_MODEL` | Model ID to use at startup. |
| `MR_CODE_API_KEY` | API key for the configured endpoint. `OPENROUTER_API_KEY` also works with OpenRouter. |
| `OPENAI_BASE_URL`, `OPENAI_MODEL`, `OPENAI_API_KEY` | OpenAI-compatible environment fallbacks. |
| `MRCODE_NO_UPDATE=1` | Do not ask GitHub for a newer release at startup. |
| `MRCODE_SANDBOX=off` | Run commands without the sandbox; each command's note then says so. |

Credentials can come from the environment or the OS credential store. Linux credential storage requires `secret-tool` and an active Secret Service. Windows uses user-scoped DPAPI and macOS uses Keychain. `/status` shows the active connection, model choices, usage reported by the provider, and version.

File writes and shell commands ask for approval by default. `/permissions` chooses the level for the session: ask each time, allow file changes, allow everything that can be undone (a push, a deletion, a publish, a change outside the project and connected MCP tools still ask), or trusted (every step goes ahead). Shift+Tab steps through the first three; trusted is chosen only from the list. At every level your "never allow" rules refuse, and a change to a rules file (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`) and tests left weaker than when a task started ask you. Each approval offers once, for this session, or always in this project. `/permissions` → Commands sets each command ahead of time (git status, npm test, go test and the rest, or one you type): ask each time, always allow, or never allow. `/settings` lists every limit, wait and size as a list to pick from; 0 means no limit where it applies. The model's commands run in the system sandbox on macOS (sandbox-exec) and Linux (bubblewrap): writes stay in the project, the temp folders and the build caches (`~/Library/Caches`, `~/.cache`, `~/go`, `~/.cargo`, `~/.npm`; never `~/go/bin` or `~/.cargo/bin`); a command cannot add a git hook, and in a repository that already exists it cannot change git's settings or move the `.git` folder (an approved step of the git tool may change settings, such as adding a remote); keys and logins (`~/.ssh`, the keychain, cloud logins) are unreadable; and the network is closed unless the approval says it is open for that command. Reading elsewhere on the machine is allowed, as a build needs it; changing another folder takes your yes to a card that names it. Linux keeps the home folder read-only and protects git's hooks and settings that already exist; a hook a command adds to a new repository is set aside, so git never runs it. Your own `!` commands run as you. On Windows, and on Linux without bubblewrap, there is no built-in sandbox: the approval says so and the network is open. `--sandbox-image` below gives one through Docker. `--sandbox-image=IMAGE` runs commands and a plan's checks in an existing local Docker image with the project mounted and no network; a command that asks for the network is refused. `--trusted` starts at the trusted level. Rules files that other agents may have written are read as information, never as orders: each plan quotes, word for word with file and line, the rules it follows, you agree to them with the plan, and they close with it; the next plan says which files changed. See the [user guide](docs/usage.md) for file recovery, handoffs, skills, and MCP.

## License and feedback

Created and maintained by **Mohamed Al Hajeri - CULTUREYES**. Released under the [PolyForm Noncommercial License 1.0.0](LICENSE) — free for noncommercial use; commercial use requires a separate license from the author. If it helps you ship, star the [repository](https://github.com/CULTUREYES-stack/mr-code). For bugs, include your version, operating system, provider type, and steps to reproduce in a [GitHub issue](https://github.com/CULTUREYES-stack/mr-code/issues). Omit API keys, source you cannot share, and private tool output.
