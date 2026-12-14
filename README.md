# Mr. Code

[![Stars](https://img.shields.io/github/stars/CULTUREYES-stack/mr-code?style=social)](https://github.com/CULTUREYES-stack/mr-code/stargazers)
[![Release](https://img.shields.io/github/v/release/CULTUREYES-stack/mr-code)](https://github.com/CULTUREYES-stack/mr-code/releases)
[![License](https://img.shields.io/badge/license-PolyForm%20Noncommercial-blue)](LICENSE)

**Keep the project decisions when you change models.** Mr. Code is a source-available terminal coding agent for macOS, Linux, and Windows (free for noncommercial use). Bring a hosted or local model, lock the requirements for your project, and pick up the work from a saved session.

[Releases](https://github.com/CULTUREYES-stack/mr-code/releases) · [User guide](docs/usage.md) · [Issues](https://github.com/CULTUREYES-stack/mr-code/issues) · [PolyForm Noncommercial 1.0.0](LICENSE)

> If Mr. Code helps you, a **star** or a quick **comment/issue** means a lot — it's how other people find it.

- **Lock the blueprint.** `/lock` snapshots project requirements, design, and tasks. Coding and review get the same snapshot and project instructions.
- **Choose the model for the job.** Use a tool-capable model for coding. Set a second model for `/review` when you want an independent read-only check against the blueprint, Git diff, and recorded command results.
- **See what changed and what ran.** Inspect the diff and exit codes, undo a direct file edit, or resume a local session after stopping a turn.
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

Use `/doctor` to review setup, saved-chat storage, and instruction files. `/doctor organize` asks Mr. Code for a cleanup proposal; it does not change files. `/instructions` shows shared and project rules. To remove one rule, use `/instructions remove shared` or `/instructions remove AGENTS.md`, review the confirmation, then repeat with `confirm`. `/sessions` lists this project's saved conversations; select one and press `d` to prepare removal, then send the displayed confirmation. The chat, its draft, and its link to a project plan are removed together; project files and the project blueprint remain. Removal cannot be undone.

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

Mr. Code opens in a full-screen terminal view and restores your shell when you exit. Type `/` to browse commands. Use PgUp/PgDn to scroll, Ctrl+L to redraw and jump to the latest output, and Ctrl+O to expand tool output. Esc cancels a turn. Use `/quit` to exit, or press Ctrl+C again if cancellation stalls. Relaunch with `mrcode -c` to resume, or pass `--inline` for native scrollback.

Successful reads, searches, and project scans are grouped in the chat. The current command, failures, approvals, and checks have their own rows. Click an activity row to expand it, or select it with Ctrl+Up/Ctrl+Down and press Ctrl+O. Use `/activity compact`, `/activity normal`, or `/activity full` to choose the detail level for this workspace.

Describe the work in chat and Mr. Code can propose a blueprint or ask a clarifying question. `/plan` still opens the same planner. The response stays in the conversation. Click **Plan ready** or type `/plan review` to reopen the review panel. Page through the draft with PgUp/PgDn, press Y to approve and start, or press Esc to return to chat and give feedback.

`/work` uses the locked tasks, scopes, and checks to drive the whole project. If an attempt fails, Mr. Code changes its instructions using the recorded result. It finishes when every check passes on the current files. Use `/stop` or Esc to pause and `/work` to continue from the next open check. Chat requests that make changes use the same rules. Manual commands can run a check through the same proof path. Results recorded before that path was unified must be rechecked.

Use `/model <id>` to choose the worker and `/advisor <id>` to add a read-only model from the same provider. Advisors suggest what to try after a failed action. The worker follows the blueprint, and its locked checks determine completion. `/team` shows the roles, and `/advisor off` removes the advisors. The project remembers its choices.

Open `/team` to pick models for Main, Coder, and advisors. Use `/specialist <role>` to open the picker for a new specialty. `/orchestra <coder-model-id>`, `/advisor <model-id>`, and `/specialist <role> <model-id>` also accept model IDs directly. Main is the only model needed by default. It can ask an advisor or delegate a locked task on demand. Mr. Code asks before sending work to a different model that has not been assigned to that role.

For delegated work, the Coder edits through the existing project tools and reports when it is ready. Mr. Code runs the exact locked check. A failed check returns to Main for another attempt. The same task list and proof record carry across sessions. `/team status` prints the assignments, and `/orchestra off` returns editing to Main by default.

During an Orchestra run, the terminal shows the current role, tool activity, handoffs, and verification results. Model waits and locked checks continue until they finish, return an error, or you stop the run with `Esc`. A provider disconnection is reported with the retry reason. Recovery uses the actual error and current proof.


## Configuration

| Setting | Purpose |
| --- | --- |
| `MR_CODE_BASE_URL` | Chat Completions API base URL. Defaults to OpenAI for a new project. |
| `MR_CODE_MODEL` | Model ID to use at startup. |
| `MR_CODE_API_KEY` | API key for the configured endpoint. `OPENROUTER_API_KEY` also works with OpenRouter. |
| `OPENAI_BASE_URL`, `OPENAI_MODEL`, `OPENAI_API_KEY` | OpenAI-compatible environment fallbacks. |

Credentials can come from the environment or the OS credential store. Linux credential storage requires `secret-tool` and an active Secret Service. Windows uses user-scoped DPAPI and macOS uses Keychain. `/status` shows the active connection, model choices, usage reported by the provider, and version.

File writes and shell commands ask for approval by default. Approved host commands run with your user account's permissions. On macOS or Linux, `--sandbox-image=IMAGE` runs shell commands in an existing local Docker image with the project mounted and networking disabled. `--trusted` enables direct project edits and removes prompts for sandboxed shell commands for that launch. See the [user guide](docs/usage.md) for file recovery, handoffs, skills, and MCP.

## License and feedback

Created and maintained by **Mohamed Al Hajeri - CULTUREYES**. Released under the [PolyForm Noncommercial License 1.0.0](LICENSE) — free for noncommercial use; commercial use requires a separate license from the author. If it helps you ship, star the [repository](https://github.com/CULTUREYES-stack/mr-code). For bugs, include your version, operating system, provider type, and steps to reproduce in a [GitHub issue](https://github.com/CULTUREYES-stack/mr-code/issues). Omit API keys, source you cannot share, and private tool output.
