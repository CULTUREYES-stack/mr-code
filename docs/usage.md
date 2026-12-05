# Mr. Code user guide

## Project continuity

- Lock `REQUIREMENTS.md`, `DESIGN.md`, and `TASKS.md` from the project root with `/lock`, or lock a single file with `/lock path/to/blueprint.md`. Use `/unlock` before locking a revised snapshot. Each request gets the locked content and the current root instructions (`AGENTS.md`, with `CLAUDE.md` and `GEMINI.md` as fallbacks).
- Send a message during a run to steer it before the next tool, or press Esc to stop. Start `mrcode -c` from the same project directory to reopen its latest session, then send a message to continue. Completed tool results are saved locally. If a run stopped before a result was recorded, Mr. Code shows the outcome as unknown and leaves the next step to the user and model. Use `/diff` to inspect tracked changes against Git HEAD.
- Sessions are saved in the operating system's user configuration directory. They contain conversation and tool output. The provider connection is configured separately, so you can resume with a different model.
- `/undo` and `/redo` preview the latest direct file edit before you confirm with its displayed identifier. If the file changed after that edit, the restore refuses to overwrite it. `/rewind chat` forks the conversation at its last prompt. Shell changes are outside file undo.
- `/proof` shows actual command exit status. When a Git workspace can be fingerprinted, it marks whether a successful command ran on the current tracked and unignored files. Check the command and what it covers before relying on the result. `/review` reviews the tracked diff and this evidence with read-only tools.
- `/fresh <note>` starts a new context with your note and recent command evidence. `/handoff` exports the conversation, tool results, blueprint, and tracked diff to a local file. `/import <file>` restores the conversation without applying source changes. Review a handoff before sharing it because it can contain source and command output.
- Launch with `--inline` if you prefer native terminal scrollback.
- The project map lists declarations from Git-tracked sources. Start with `--gopls` to enable Go definitions and references using an already installed `gopls`.

## Skills and MCP

Use `/skills list [filter]` to browse project and device skills. Discovery includes `skills.md`, standard `SKILL.md` directories under `.agents/skills`, and supported Codex, Claude Code, Cursor, and GitHub Copilot paths. Inspect a skill with `/skills show <name>`, activate it for the session with `/skills use <name>`, or clear it with `/skills off`. Use `project` for the root file. Activation loads the instructions. Tool permissions still apply.

Use `/mcps list [filter]` to browse saved profiles and discover existing servers from supported project and device configs, including Codex, Claude Code, Cursor, VS Code, Copilot CLI, and OpenCode. `/mcps show <name>` shows the source and remote origin or local executable. Discovery only reads configuration.

- `/mcps connect docs https://example.com/mcp DOCS_MCP_TOKEN` connects to a Streamable HTTP server. Set the token in that environment variable first, or omit the variable for a server without authentication.
- `/mcps stdio tools ["my-mcp-server","--flag"]` starts a local server. The command must already be installed. Commands and arguments are saved with the profile, so put credentials in the server's environment instead of the argument array.
- `/mcps connect docs` connects a discovered server or reconnects a saved profile. For a discovered remote server that needs credentials, `/mcps auth docs DOCS_MCP_TOKEN` connects using the token you supply for Mr. Code. Other apps' sign-ins remain separate. `/mcps disconnect docs` closes the connection. Saved servers stay disconnected at startup.

Mr. Code exposes the connected server's tools to the selected model and asks before sending arguments to a server. MCP auth values provided through the environment are omitted from the profile. The integration supports MCP tools over stdio or Streamable HTTP.
