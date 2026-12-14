# Mr. Code user guide

## Project continuity

- Use `/new` to start a conversation, `/resume` or `/sessions` to search saved conversations by ID or first prompt. Use `/resume latest` to go straight to the most recent one. A continued conversation is saved separately so the earlier copy stays available.
- To remove a saved conversation, choose it in `/sessions`, press `d`, and send the exact confirmation shown. This removes only that chat and its private draft/plan link; project files and the project blueprint stay. `/doctor` reviews setup, storage, and instruction files; `/doctor organize` provides a cleanup proposal without editing files. Use `/instructions` to review rules, and `/instructions remove shared` or `/instructions remove AGENTS.md` followed by the displayed confirmation to remove one rule file.
- Lock `REQUIREMENTS.md`, `DESIGN.md`, and `TASKS.md` from the project root with `/lock`, or lock a single file with `/lock path/to/blueprint.md`. Use `/unlock` before locking a revised snapshot. Each request gets the locked content and the current root instructions (`AGENTS.md`, with `CLAUDE.md` and `GEMINI.md` as fallbacks).
- Send a message during a run to steer it before the next tool, or press Esc to stop. Start `mrcode -c` from the same project directory to reopen its latest session, then send a message to continue. Completed tool results are saved locally. If a run stopped before a result was recorded, Mr. Code shows the outcome as unknown. Use `/diff` to inspect changes against Git HEAD, including new files that Git does not ignore.
- Sessions are saved in the operating system's user configuration directory. They contain conversation and tool output. The provider connection is configured separately, so you can resume with a different model.
- `/undo` and `/redo` preview the latest direct file edit before you confirm with its displayed identifier. If the file changed after that edit, the restore refuses to overwrite it. `/rewind chat` forks the conversation at its last prompt. Shell changes are outside file undo.
- `/proof` shows actual command exit status. When a Git workspace can be fingerprinted, it marks whether a successful command ran on the current tracked and unignored files. Check the command and what it covers before relying on the result. `/review` uses the same project diff as `/diff` and reads the recorded command results.
- `/fresh <note>` starts a new context with your note and recent command evidence. `/handoff` exports the conversation, tool results, blueprint, and project diff to a local file. `/import <file>` restores the conversation without applying source changes. Review a handoff before sharing it because it can contain source and command output.
- Use the mouse wheel or Page Up and Page Down to read earlier output while a response streams. Scroll back to the bottom or press Ctrl+L to follow new output. Ctrl+O unfolds tool output. Launch with `--inline` for native terminal scrollback.
- Use `/context` for the model, workspace, and context summary, `/permissions` for the active approval settings, and `/providers` to choose a provider.
- The project map lists declarations from Git-tracked sources. Start with `--gopls` to enable Go definitions and references using an already installed `gopls`.

## Discuss, build, and verify a locked job

Use `/mode guided` to talk through an idea with read-only tools. Developer mode is the default and keeps direct prompts and existing shortcuts. Use `/discuss <question>` for read-only investigation in either mode. Switch using `/mode developer`.

Use `/plan <idea>` to draft a blueprint in the terminal. Read the draft and use `/lock draft` when you agree. You can also add the exact acceptance commands to your own blueprint file and use `/lock`.

```markdown
- [ ] Users can complete checkout in the running app :: npm run test:e2e
- [ ] The app builds through its public entry point :: npm run build
```

Run `/work <objective>` to start the job, or `/work` to resume it with the same objective. Mr. Code carries the verified progress and the next unmet check into each model turn. Shell and edit approvals still apply. If the model stops advancing a job, Mr. Code tries a different step and leaves the job open if it cannot make progress.

Use `/proof` for the checks and recorded command results. The same records apply across conversations. A passing result only counts for the workspace it verified. A later failure or tracked or unignored change can reopen the job. Use commands that cover the real user workflow, since the score measures the checks you defined.

## Shell shortcuts and approvals

Enter `!command` to run a shell command in the current project. It uses the same approval, execution, and evidence path as model-requested shell commands. Esc cancels the active command. A passing check receives workspace credit when the tracked and unignored files match before and after it runs.

Choose `A` on a shell approval to remember that exact command in this project. Use `/rules` to list the approval IDs and `/rules revoke <ID>` to remove one. Other approval prompts offer one-time consent.

## Skills and MCP

Open `/skills` to search project and device skills in a dedicated panel. Use Enter to read the selected skill or Ctrl+K to edit its activation command inside the panel. Skills are listed by name and marked as project or installed. To add a skill from [NVIDIA](https://github.com/NVIDIA/skills) or another GitHub repository, place its whole folder, including `SKILL.md` and any supporting files, under your project’s `.agents/skills/` or your home directory’s `.agents/skills/`. Open `/skills` again to see it. Discovery also includes existing `.github/skills` project directories and supported device install paths. Use `project` for the root file and `/skills off` to clear the active skill.

Open `/mcps` to search saved profiles and discover existing servers from supported project and device configs, including Codex, Claude Code, Cursor, VS Code, Copilot CLI, and OpenCode. Use Enter to see where a server came from, or Ctrl+K to edit and run its setup, connect, or disconnect command inside the MCP panel. Discovery only reads configuration.

You can browse and inspect skills and servers while the model is working. A skill you activate or a server you connect during a turn is available from the next turn.

- `/mcps connect docs https://example.com/mcp DOCS_MCP_TOKEN` connects to a Streamable HTTP server. Set the token in that environment variable first, or omit the variable for a server without authentication.
- `/mcps stdio tools ["my-mcp-server","--flag"]` starts a local server. The command must already be installed. Commands and arguments are saved with the profile, so put credentials in the server's environment instead of the argument array.
- `/mcps connect docs` connects a discovered server or reconnects a saved profile. For a discovered remote server that needs credentials, `/mcps auth docs DOCS_MCP_TOKEN` connects using the token you supply for Mr. Code. Other apps' sign-ins remain separate. `/mcps disconnect docs` closes the connection. Saved servers stay disconnected at startup.

Mr. Code exposes the connected server's tools to the selected model and asks before sending arguments to a server. MCP auth values provided through the environment are omitted from the profile. The integration supports MCP tools over stdio or Streamable HTTP.

## Browser and computer control (via MCP)

Browser and desktop control are added by connecting existing MCP servers — no extra flags.

- **Browser (Playwright MCP).** With Node.js installed, register and connect it:
  - `/mcps stdio playwright ["npx","-y","@playwright/mcp@latest"]`
  - `/mcps connect playwright`
  The model then gets tools to open pages, click, type, and screenshot.
- **Desktop computer use.** Connect a computer-use MCP server for your OS the same way (`/mcps stdio <name> ["<command>","<args>"]`, then `/mcps connect <name>`). Only enable it when you intend to hand over the machine; every MCP tool call still goes through your approval mode (Auto / Allow / Deny).

Saved servers stay disconnected at startup; reconnect with `/mcps connect <name>`.
