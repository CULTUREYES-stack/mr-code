# Mr. Code — Product Requirements (Draft)

**Status:** Revised clean-start requirements. This document replaces assumptions that a deleted or unverified implementation has already proven. Open questions are marked explicitly.

## Product

Mr. Code is a standalone, English-default terminal coding agent. It works from a project directory with a model provider chosen by the owner, inspects and changes code through reviewable tools, reports what it actually did, and preserves resumable work. It must run without OpSoul; OpSoul may later be connected as an optional model/provider.

## Target experience

The owner starts Mr. Code inside a repository, chooses/configures a provider and model, describes a task in natural language, and sees the agent inspect context, ask tools to act, and report results. The model is free to decide its approach. Workflow signals such as repository status, current changes, outstanding tool calls, and recent verification outcomes help it decide what next; they are not a hard-coded plan.

## Functional requirements

### First end-to-end slice
- Start from the current working directory; show project root and Git state when available.
- Configure an OpenAI-compatible chat-completions endpoint, model, and API key. Read credentials only from environment or a permission-restricted local config; never print or include keys in logs, prompts, session exports, or error messages.
- Stream assistant output and support structured tool calls when the provider supports them. Clearly report unsupported capabilities rather than silently degrading.
- Include a small core tool set: list files, read file, search text, apply explicit patch, inspect Git status/diff, and run a command after owner approval.
- Constrain filesystem tools to the selected project root by default, handle symlinks deliberately, and reject path traversal. Command execution must disclose cwd and command and require approval by default. Do not claim OS sandboxing unless an actual backend enforces it.
- Show each tool call, result, failure, and permission decision. Permit the owner to stop a run. Avoid hidden background work.
- Store sessions locally and resume them. Provide a clear session list/selection and handle corrupt or partial records without silently losing data.
- End each turn with a truthful summary of changed files and checks actually run, including failures and unverified items.

### Extensibility
- Provider interface supports streaming text, tool-call arguments, usage/capability reporting, cancellation, and errors. Provider adapters declare capabilities rather than assuming API compatibility.
- MCP servers, skills, hooks, LSP, and multi-agent/team mode are future integrations. Each must have discovery, trust configuration, visible status, timeouts/cancellation, and tests before being called supported.
- MCP startup must not block an unrelated first response. Connections may be lazy/asynchronous; expose connection status and failures.
- Skills are discoverable instruction packages, loaded only when relevant and shown to the owner. A prompt template is not equivalent to a full skills system.

### Terminal and accessibility
- English is the default product language. User-selected language should not change product assumptions or restrict model/provider choice.
- Test Unicode, narrow terminal widths, resize, scrollback, copy/paste, Ctrl-C cancellation, SSH/tmux, and common macOS/Linux terminals. Arabic and RTL are compatibility cases to test intentionally, not an assumed product default.
- A full-screen TUI is optional until it demonstrably preserves normal terminal ergonomics.

### Privacy and operations
- Local-first data and no telemetry by default.
- No silent update, auto-install, or background daemon.
- Provide diagnostics that redact secrets and identify OS/provider/tool capability accurately.
- Install/update/rollback/uninstall support is required before general release; do not claim platform support before testing it.
- Configuration import is previewed and owner-selected; never copy credentials without explicit consent.

## Quality and acceptance

A feature is accepted only when its behavior is tested at the relevant layer and its user-facing path has been exercised. Unit tests can use mocks but are not proof of provider compatibility or end-to-end usability.

For the first slice, acceptance requires: `go test ./...`; a build; tests for path traversal, symlink escape, cancellation, tool argument validation, session recovery, and secret redaction; a local mock OpenAI-compatible server test covering stream + tool round-trip; and a recorded manual run in a real repository. A live provider test is a separate check and must not be claimed until credentials are provided and the request succeeds.

Measure latency, token/cost usage where available, session size, and MCP connection delay. Compare one-model execution with optional review modes on identical tasks before deciding whether multi-model behavior should be default.

## Non-goals for the first slice

- Forcing a fixed plan/build/test workflow.
- Three-model consensus or autonomous delegation as a default.
- Claiming universal provider, MCP, LSP, or OS sandbox compatibility.
- Sending entire repositories or the complete product plan to the model on every turn.
- Telemetry, silent updates, or unapproved access outside the project.

## Open decisions

- Exact streaming terminal UI library.
- Config/session storage format and migration strategy.
- Which OpenAI-compatible providers to test first beyond a local mock.
- Whether a later release adds native Anthropic protocol or relies on compatible gateways.
- OS-specific sandbox backend and its guarantees.
