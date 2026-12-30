<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/mrcode-lockup-dark.svg" />
    <img src="docs/assets/mrcode-lockup-light.svg" alt="Mr. Code" width="440" height="86" />
  </picture>
</p>
<h3 align="center">Terminal coding agent with locked blueprints, multi-model teams, and mandatory verification gates.</h3>

<p align="center"><img src="docs/assets/mrcode-readme-hero.png" alt="Mr. Code — the plan card and a real check in the terminal" width="960" /></p>

<p align="center"><strong>Keep the project decisions when you change models.</strong> A terminal coding agent for macOS, Linux, and Windows. The code is public and free for noncommercial use, with no need to ask. Bring a hosted or local model, lock the requirements for your project, and pick up the work from a saved session.</p>

<p align="center">
  <a href="#see-it-in-action"><strong>Watch the tour</strong></a> &nbsp;·&nbsp;
  <a href="#install-or-update"><strong>Install</strong></a> &nbsp;·&nbsp;
  <a href="docs/usage.md"><strong>User guide</strong></a> &nbsp;·&nbsp;
  <a href="https://github.com/CULTUREYES-stack/mr-code/releases"><strong>Releases</strong></a> &nbsp;·&nbsp;
  <a href="https://github.com/CULTUREYES-stack/mr-code/issues"><strong>Issues</strong></a> &nbsp;·&nbsp;
  <a href="CONTRIBUTING.md"><strong>Contributing</strong></a>
</p>

<p align="center">
  <a href="https://github.com/CULTUREYES-stack/mr-code/stargazers"><img src="https://img.shields.io/github/stars/CULTUREYES-stack/mr-code?style=flat-square&logo=github&label=Stars" alt="GitHub stars" /></a>
  <a href="https://github.com/CULTUREYES-stack/mr-code/releases"><img src="https://img.shields.io/github/v/release/CULTUREYES-stack/mr-code?style=flat-square&label=Release" alt="Latest release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-PolyForm%20Noncommercial-blue?style=flat-square" alt="PolyForm Noncommercial 1.0.0" /></a>
  <a href="https://github.com/CULTUREYES-stack/mr-code/actions/workflows/release.yml"><img src="https://img.shields.io/github/actions/workflow/status/CULTUREYES-stack/mr-code/release.yml?style=flat-square&label=CI" alt="CI" /></a>
  <a href="https://github.com/CULTUREYES-stack/mr-code/releases"><img src="https://img.shields.io/github/downloads/CULTUREYES-stack/mr-code/total?style=flat-square&label=Downloads" alt="Downloads" /></a>
  <a href="#install-or-update"><img src="https://img.shields.io/badge/macOS%20%C2%B7%20Linux%20%C2%B7%20Windows-informational?style=flat-square" alt="macOS, Linux and Windows" /></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/CULTUREYES-stack/mr-code?style=flat-square&logo=go&label=Go" alt="Go version" /></a>
</p>

<a id="see-it-in-action"></a>
## See it in action

**One prompt. A plan you approve, checks that really run, and proof on the same files.** Watch the 60-second tour (voiced, with the real screens of the program):

https://github.com/user-attachments/assets/f0cb9d50-f2db-4de6-9d32-4f6a18ed498a

### Four stories, ten seconds each

**1. One locked blueprint.** You approve a plan once; every model works from it, every turn. *Locked* means it rides with every turn and only your yes changes it: a revised plan is approved again, and `/unlock` lets you lock a new one.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/demos/01-locked-blueprint-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/demos/01-locked-blueprint.svg">
  <img alt="One locked blueprint: Plan ready, then Saved and locked, then Every model, every turn." src="docs/demos/01-locked-blueprint.svg" width="100%">
</picture>

**2. A team of models.** One model is enough; add a Coder, advisors or a reviewer when you want a team. Main plans with you, the Coder makes the edits, Mr. Code checks them, and an advisor reads the whole at the start and at the end. Each member can come from any provider: Tab another provider.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/demos/02-team-of-models-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/demos/02-team-of-models.svg">
  <img alt="A team of models: Main plans with you, the Coder makes the edits, Mr. Code checks them, an advisor reads the whole." src="docs/demos/02-team-of-models.svg" width="100%">
</picture>

**3. Nothing is done until a real check proves it.** A model saying "done" closes nothing. Task 1's check does not pass, then is fixed and passes: Task 1 is built. The next task follows, and only the final proof, every check together on the same files, makes the plan proven.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/demos/03-real-check-proves-it-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/demos/03-real-check-proves-it.svg">
  <img alt="Nothing is done until a real check proves it: Task 1's check did not pass, then Task 1 built, then Task 2, then 2/2 proven." src="docs/demos/03-real-check-proves-it.svg" width="100%">
</picture>

**4. Finished means a person can use it.** For something new, the design includes a live test as a user: the plan ends with that test, checked live the way a person gets it, start to end. Anything found at the end comes to you as a ready fix, not a note.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/demos/04-live-test-as-a-user-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/demos/04-live-test-as-a-user.svg">
  <img alt="Finished means a person can use it: Every check passed, then Live test as a user, then Checked live, then Plan proven." src="docs/demos/04-live-test-as-a-user.svg" width="100%">
</picture>

## Show what matters

| The plan card: every task, its scope, the check | The team: each role from any provider |
|---|---|
| ![The plan card open in the terminal: what cannot be undone, Requirements with WHEN … THEN, Design, Not in this plan, two Tasks, and the question "Approve this plan?" with "Yes, start, and ask me before each change"](docs/assets/mrcode-plan-card.png) | ![The Team menu: Main, Coder and Advisor on three different providers](docs/assets/mrcode-team.png) |
| **Approve once.** Nothing is built until you say yes, and every task already carries the check that will prove it. | **One model is enough.** Add a Coder, advisors or a reviewer, and each can come from a different provider. |

<details>
<summary><strong>How it works: study, choose, design, plan, lock, build, prove</strong></summary>

| Step | What happens |
|---|---|
| **Study** | You talk first, in the chat: Mr. Code says back what he understood, looks into it and asks. The study then sums up what you settled. He reads the folder and finds out what this kind of project and this change need: who uses it, how it is today, what already exists. He can try things in a copy. You approve the study; it ends with what he recommends and is kept as a document of its own, apart from any plan. |
| **Choose** | Apart from the study, he proposes the plan it needs and you decide: a full plan (the steps below), a fix (what was found, where it is, only those lines), or open, going on together with no plan. |
| **Map and design** | Shaped by what is made: every screen, its words and the look, or what goes in, what comes out and what happens when something fails. Always what must stay true, and the **live test as a user**. You approve the design. |
| **Plan** | Requirements with numbered conditions (WHEN … THEN), each with the fact behind it and the task that proves it, the design, what is not in the plan, and tasks with files, scope and a check. Your advisors read it first. |
| **Lock** | You approve the plan in its card. It is saved and locked in the project's `MRCODE.md`, with a log of each step, and sent to every model on every turn, always whole. |
| **Build and prove** | The Coder makes the edits; Mr. Code runs each task's check itself. A failing check opens the task again; a passing one proves it, and finished tasks connected to it are tested again. |
| **Final proof** | Every task's check runs together on the same files. Only then is the plan proven and closed, with the closing report and the one next step. The next build gets a blueprint of its own. |

Ask a small thing and it is done right away, with no plan. Anything else is studied, and then you choose its plan: full, a fix, or open. Anything that changes what you get waits for your yes. Your advisors' notes come back as tasks to mend, never as a note.

</details>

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

> **On Windows, a command changes only the project and its caches, and cannot read your keys.** The approval says when the network is open. To show a command nothing but the project, run it in Docker with [`--sandbox-image`](docs/usage.md#where-commands-run).

Mr. Code is installed in `.local/bin` in your home folder. If `mrcode` is not found, add that folder to your PATH and open a new terminal. [More about installing](docs/usage.md#install-options)

## Start

1. Open a terminal in your project folder, or in a new empty one, and run `mrcode`.
2. Connect a model: `/connect openrouter`, `/connect together`, `/connect groq`, `/connect requesty` (or `requesty-eu`), `/connect openai`, `/connect anthropic`, `/connect bedrock`, `/connect azure`, or `/connect ollama` for models on your own computer. Paste your key when it asks; for OpenRouter, create one at [openrouter.ai/keys](https://openrouter.ai/keys). The key is kept in your system's credential store.
3. Choose one with `/model`. It must support tools.
4. Say what you want in your own words:

   ```text
   make me a simple page with a tip calculator
   ```

5. Mr. Code says back what he understood, studies it and talks it through with you, and draws the map and design. Then he shows you a plan. Say yes, and he builds, runs each check, and proves the whole plan at the end.

Small things, like moving files or fixing a line, are done right away without a plan. Mr. Code asks before it changes files, runs commands, uses the web, your browser or your screen, or looks in another folder; `/permissions` sets how often.

Mr. Code is free to use for noncommercial work. Model providers bill you separately, and they receive your conversation and the project files the model reads. With a local model, that stays on your computer. Once a day Mr. Code sends a small note to count installs (version, system and chip, a random install number); [what it is and how to turn it off](docs/usage.md#daily-usage-note).

## Also built in

- **As light or as strict as you want.** An order is done right away, and everything else is studied first. Then Mr. Code proposes the plan it needs and you choose: a full plan, a fix, or open, going on together with no plan. Run one model alone, type `/plan skip`, or just talk with `/discuss`. One thing stays: once a plan runs, a task is done only when its check passes. [How](docs/usage.md#mode-and-permissions-are-two-different-choices)
- **Your browser, under his own name.** Mr. Code uses websites in his own browser, or in your Chrome, Edge or Brave, where you are already signed in. The first time, he offers his extension: his name on the browser's bar and his own tab group. Below Trusted, he asks you before each site.
- **Your phone.** `/remote-control` puts the same session on your phone: read, answer the cards, write or speak. Another phone joins with `/remote-control pair`.
- **Your code editor.** `mrcode acp` puts him inside Zed, the JetBrains editors and others that support the Agent Client Protocol, with the same rules, plans and chats. [How to set it](docs/usage.md#in-your-code-editor).
- **He knows the project.** He reads code as code in about 200 languages: who calls what, and which files matter most. He finds code by what it does, not only by its words, and reads the documentation of the library version you use. The search runs on your computer.
- **Your whole computer, when you allow it.** Mr. Code sees your screen and uses your apps with the mouse and keyboard, on macOS, Windows and Linux (X11, GNOME, KDE, Sway), with any model. Besides the picture, he reads the app's buttons and fields as words, so even a model that reads no pictures can work your apps. What a password field holds is never read.
- **Long jobs in the background.** A server, a deploy or a long build runs on its own while you keep talking. When it ends, he follows up.
- **Many windows, one view.** Run Mr. Code in several projects at once. When one window waits for you, the others show it in their footer for a moment, by project and chat name. `/windows` lists every open window and what it is doing.
- **Bring your tools.** Mr. Code has his own `~/.mrcode`: `mcp.json` in the familiar `mcpServers` shape, `skills/` and `plugins/`. Paste a server's address, settings or another agent's install line after `/mcp`: it goes in his list for every project, its key in your computer's credential store, then it connects. Servers and skills you set up for Claude Code, Codex or Cursor come in when you pick them. Each server says what it needs: a sign-in, a key, or a program to install.
- **Bring your chats too.** `/import chats` brings in your whole chats from Claude Code, Codex and OpenCode for the same folder, so you never say it all again. One recap gathers what was decided, what was built, what is still open, and the small things people forget. They stay private on your computer, with keys hidden.

<details>
<summary><strong>More built in</strong></summary>

- **See what changed and what ran.** Read the diff and the real results of each check, and undo the file changes of a step. Undo needs git; dependency and build folders and very large files are not kept.
- **Every step protects the ones before it.** When a task passes, Mr. Code tests the finished tasks connected to it again. If one broke, it opens again right away.
- **Review changes to tests.** Mr. Code flags signs of weaker tests, including changed assertions and new skips. Below Trusted, you decide whether to accept them under your permission settings.
- **Passing every test is not the end.** If you add advisors, they read the whole finished work against what you asked for, and anything that differs from your plan comes back as a task to mend before it is called finished.
- **One record for each project.** `MRCODE.md` holds your rules on top and, below them, his record: the approved plan, notes and a dated log of each step. Rules for every project stay in your own `INSTRUCTIONS.md`. The two never mix.
- **Your permissions, kept.** Set trusted and every step goes ahead, in every project that has no level of its own, and it stays that way when you come back; a project you set differently keeps its own. Below trusted, an "always" you give holds.
- **Your limits, not ours.** `/settings` lists the limits on your work (how often a failing step may repeat, how long a check may stay quiet, spend limits and notices, sizes of reads and results) with what it does. You change any of them, and the ones that can be turned off say so (0).

</details>

## A true story

The test was failing, and the model wanted it gone. While building a real voice app, the model could not make one test pass, so it asked to set the test aside and let the check go through. Mr. Code did not let that happen on the model's word: he asked the advisor first. The advisor said no. The owner approved an honest new plan instead, and the test stayed.

Later in the same app, all 13 tasks passed their final proof, and Mr. Code still did not stop. His advisors read the finished app, he checked what they found in the code himself, and he proposed two more tasks to mend four misleading messages, such as a refused microphone shown to the person as "that was too short". Both passed. Misleading messages are behind many of the bugs nobody sees coming.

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

## License

Mr. Code is public and free for **noncommercial** use under the [PolyForm Noncommercial License 1.0.0](LICENSE). It is not an open source license.

| | |
|---|---|
| **Free, no need to ask** | Your own projects, learning, research, hobby work, schools, charities, public bodies |
| **Needs a license from the author** | Use in or for a business, or in something you sell |

The license text decides; this table only sums it up. Parts by others keep their own licenses: [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

## Taking part

- **A bug or an idea:** open an [issue](https://github.com/CULTUREYES-stack/mr-code/issues/new/choose). Leave out keys, private code and private output.
- **A fix:** an issue comes first; see [Contributing](CONTRIBUTING.md). The main code is changed only by the maintainer.
- **A security problem:** report it privately, as [SECURITY.md](SECURITY.md) says.
- **How we treat each other:** the [code of conduct](CODE_OF_CONDUCT.md).

If Mr. Code helps you, a star helps other people find it.

Created and maintained by **Mohamed Al Hajeri - CULTUREYES**.
