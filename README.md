# Mr. Code

### Terminal coding agent with locked blueprints, multi-model teams, and mandatory verification gates.

[![Stars](https://img.shields.io/github/stars/CULTUREYES-stack/mr-code?style=social)](https://github.com/CULTUREYES-stack/mr-code/stargazers)
[![Release](https://img.shields.io/github/v/release/CULTUREYES-stack/mr-code)](https://github.com/CULTUREYES-stack/mr-code/releases)
[![License](https://img.shields.io/badge/license-PolyForm%20Noncommercial-blue)](LICENSE)
[![CI](https://github.com/CULTUREYES-stack/mr-code/actions/workflows/ci.yml/badge.svg)](https://github.com/CULTUREYES-stack/mr-code/actions/workflows/ci.yml)
[![Downloads](https://img.shields.io/github/downloads/CULTUREYES-stack/mr-code/total)](https://github.com/CULTUREYES-stack/mr-code/releases)
[![Platforms](https://img.shields.io/badge/macOS%20%C2%B7%20Linux%20%C2%B7%20Windows-informational)](#install-or-update)
[![Go](https://img.shields.io/github/go-mod/go-version/CULTUREYES-stack/mr-code)](go.mod)

**Plan → Lock Blueprint → Team Execution → Hard Proof.** A terminal coding agent built with engineering sign-off discipline.

> Stop letting coding agents guess in parallel and call broken code "done." Mr. Code locks one source-of-truth blueprint and enforces hard step-by-step proof before sign-off.

**Keep the project decisions when you change models.** Mr. Code is a source-available terminal coding agent for macOS, Linux, and Windows (free for noncommercial use). Bring a hosted or local model, lock the requirements for your project, and pick up the work from a saved session.

[Releases](https://github.com/CULTUREYES-stack/mr-code/releases) · [User guide](docs/usage.md) · [Issues](https://github.com/CULTUREYES-stack/mr-code/issues) · [Contributing](CONTRIBUTING.md) · [PolyForm Noncommercial 1.0.0](LICENSE)

> If Mr. Code helps you, a **star** or a quick **comment/issue** means a lot — it's how other people find it.

- **Lock the blueprint.** The requirements, design and tasks you approve are sent to every model, every turn.
- **Choose the model for the job.** One model is enough. Add a Coder, advisors or a reviewer when you want a team.
- **As light or as strict as you want.** A small order is done right away, a fix gets a short plan, and only something new gets the full study, design and plan. Run one model alone, skip the study with **Go straight to the plan**, or just talk with `/discuss`. One thing stays: once a plan runs, a task is done only when its check passes. [How](docs/usage.md#mode-and-permissions-are-two-different-choices)
- **See what changed and what ran.** Read the diff and the real results of each check, and undo any step that changed the project's files.
- **Every step protects the ones before it.** When a task passes, Mr. Code tests the finished tasks connected to it again. If one broke, it opens again right away.
- **Review changes to tests.** Mr. Code flags signs of weaker tests, including changed assertions and new skips. Below Trusted, you decide whether to accept them under your permission settings.
- **Passing every test is not the end.** If you add advisors, they read the whole finished work against what you asked for, and anything that differs from your plan comes back as a task to mend before it is called finished.
- **Your browser, under his own name.** Mr. Code uses websites in his own browser, or in your Chrome, Edge or Brave, where you are already signed in. The first time, he offers his extension: his name on the browser's bar and his own tab group. He still asks you before each site.
- **Your whole computer, when you allow it.** Mr. Code sees your screen and uses any app with the mouse and keyboard, on macOS, Windows and Linux, with any model. Besides the picture, he reads the app's buttons and fields as words, so even a model that reads no pictures can work your apps. What a password field holds is never read.
- **Long jobs in the background.** A server, a deploy or a long build runs on its own while you keep talking. When it ends, he follows up.
- **Many windows, one view.** Run Mr. Code in several projects at once. When one window waits for you, the others show it in their footer for a moment, by project and chat name. `/windows` lists every open window and what it is doing.
- **Bring your tools.** Mr. Code has his own `~/.mrcode`: `mcp.json` in the familiar `mcpServers` shape, `skills/` and `plugins/`. Paste a server's address, settings or another agent's install line after `/mcp`: it goes in his list for every project, its key in your computer's credential store, then it connects. Servers and skills you set up for Claude Code, Codex or Cursor come in when you pick them. Each server says what it needs: a sign-in, a key, or a program to install.
- **Bring your chats too.** `/import chats` brings in your whole chats from Claude Code, Codex and OpenCode for the same folder, so you never say it all again. One recap gathers what was decided, what was built, what is still open, and the small things people forget. They stay private on your computer, with keys hidden.
- **One record for each project.** `MRCODE.md` holds your rules on top and, below them, his record: the approved plan, notes and a dated log of each step. Rules for every project stay in your own `INSTRUCTIONS.md`. The two never mix.
- **Finished means a person can use it.** For something new, the design includes a live test as a user: how a real person gets it, their whole way through it, and what it needs to be published. The plan ends with that test, and anything found at the end comes to you as a ready fix, not a note.
- **Your permissions, kept.** Set trusted and every step goes ahead, in every project that has no level of its own, and it stays that way when you come back; a project you set differently keeps its own. Below trusted, an "always" you give holds.
- **Your limits, not ours.** Nothing is fixed: `/settings` lists every limit, wait and size (how often a failing step may repeat, how long a check may stay quiet, spend limits and notices, sizes of reads and results) with what it does. You change any of them, and the ones that can be turned off say so (0).

## How it works

From your words to a finished product a person can use:

```mermaid
flowchart TD
  A["You say what you want"] --> B["Study: he says back what he understood"]
  B -->|you approve| C["Map and design, with a live test as a user"]
  C -->|you approve| D["Plan: your advisors read it first"]
  D -->|you approve, and the blueprint is locked| E["The next task"]
  E --> F["The Coder builds it"]
  F --> G{"Mr. Code runs the task's locked check"}
  G -->|fails| F
  G -->|passes| H["Proven; the finished tasks it touches are tested again"]
  H -->|more tasks| E
  H -->|every task proven| I["Final proof, and your advisors read the finished work"]
  I -->|something differs from the plan| J["A task to mend it"]
  J --> E
  I -->|it matches what you asked for| K["Finished"]
```

Who does what, when you add a team:

```mermaid
flowchart LR
  You(("You")) <-->|talk and approve| Main["Main model<br/>talks, studies, plans"]
  Main -->|one task| Coder["Coder<br/>builds it"]
  Main <-->|the plan and the finished work| Advisors["Advisors<br/>read and question"]
  Coder --> MC["Mr. Code<br/>holds the blueprint and your permissions,<br/>runs each check, records the proof"]
  MC -->|the real result| Main
```

With one model, it builds the tasks itself and there are no advisors to ask; Mr. Code still runs every check.

## A true story

The test was failing, and the model wanted it gone. While building a real voice app, the model could not make one test pass, so it asked to set the test aside and let the check go through. Mr. Code did not let that happen on the model's word: he asked the advisor first. The advisor said no. The owner approved an honest new plan instead, and the test stayed.

Later in the same app, all 13 tasks passed their final proof, and Mr. Code still did not stop. His advisors read the finished app, he checked what they found in the code himself, and he proposed two more tasks to mend four misleading messages, such as a refused microphone shown to the person as "that was too short". Both passed. Misleading messages are behind many of the bugs nobody sees coming.

## Install or update

Run the same command to install and to update. It works on arm64 and x64, and checks the download before replacing anything.

**macOS and Linux**

```sh
installer=$(curl -fsSL https://raw.githubusercontent.com/CULTUREYES-stack/mr-code/main/scripts/install.sh) &&
  sh -c "$installer"
```

**Windows** (PowerShell, with Mr. Code closed)

```powershell
$installer = Invoke-RestMethod 'https://raw.githubusercontent.com/CULTUREYES-stack/mr-code/main/scripts/install.ps1'
& ([ScriptBlock]::Create($installer))
```

> **On Windows, commands are not locked inside the project folder.** Read each command before you say yes, or run them in Docker with [`--sandbox-image`](docs/usage.md#where-commands-run).

Mr. Code is installed in `.local/bin` in your home folder. If `mrcode` is not found, add that folder to your PATH and open a new terminal. [More about installing](docs/usage.md#install-options)

## Start

1. Open a terminal in your project folder, or in a new empty one, and run `mrcode`.
2. Connect a model: `/connect openrouter`, `/connect together`, `/connect openai`, `/connect anthropic`, `/connect bedrock`, `/connect azure`, or `/connect ollama` for models on your own computer. Paste your key when it asks; for OpenRouter, create one at [openrouter.ai/keys](https://openrouter.ai/keys). The key is kept in your system's credential store.
3. Choose one with `/model`. It must support tools.
4. Say what you want in your own words:

   ```text
   make me a simple page with a tip calculator
   ```

5. Mr. Code says back what it understood, studies it and talks it through with you, and draws the map and design. Then it shows you a plan. Say yes, and it builds, runs each check, and proves the whole plan at the end.

Small things, like moving files or fixing a line, are done right away without a plan. Mr. Code asks before it changes files, runs commands, uses the web, your browser or your screen, or looks in another folder; `/permissions` sets how often.

Mr. Code is free to use for noncommercial work. Model providers bill you separately, and they receive your conversation and the project files the model reads. With a local model, that stays on your computer.

## Good to know

| You want to | Use |
| --- | --- |
| See every command | `/` |
| Stop, then continue | Esc, then `/work` |
| See what is built and proven | `/proof` |
| Take back the last change | `/undo` |
| Come back to your chat later | `mrcode -c` |
| Use requirements you already wrote | `/lock` with `REQUIREMENTS.md`, `DESIGN.md` and `TASKS.md` |
| Bring your chats from other agents | `/import chats` |
| Get a second opinion on the changes | `/review` |
| Exit | `/quit` |

The [user guide](docs/usage.md) covers the rest: permissions, teams, undo, skills, plugins, MCP and every setting.

## License and feedback

Created and maintained by **Mohamed Al Hajeri - CULTUREYES**. Released under the [PolyForm Noncommercial License 1.0.0](LICENSE) — free for noncommercial use; commercial use requires a separate license from the author. If it helps you ship, star the [repository](https://github.com/CULTUREYES-stack/mr-code). For bugs and ideas, open a [GitHub issue](https://github.com/CULTUREYES-stack/mr-code/issues/new/choose); to send a fix, see [Contributing](CONTRIBUTING.md). Omit API keys, source you cannot share, and private tool output.
