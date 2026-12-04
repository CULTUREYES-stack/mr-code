# Mr. Code

A model-led coding agent for real software projects.

This repository is the clean-start implementation. It is English-first by default; language and terminal compatibility should be deliberate, user-controlled, and tested.

## Product direction

Mr. Code provides a capable model with project context, tools, and workflow signals. It does not prescribe a fixed plan/build/test sequence. The model can choose what to do next; the runtime reports state and enforces owner-configured permissions around filesystem, processes, network, and extensions.

## Initial vertical slice

- Go CLI that starts in a project directory.
- OpenAI-compatible chat-completions provider, configurable by endpoint, model, and environment-based API key.
- Streaming conversation and tool calls.
- Project-aware tools for listing/reading/searching files, applying explicit edits, inspecting Git state/diff, and running commands with clear approval boundaries.
- Durable, resumable sessions.
- Visible workflow state and tool results, not a mandatory workflow.

MCP, skills, richer terminal UI, provider-specific APIs, sandbox backends, LSP, and team mode are designed as extensions and will be added behind stable interfaces after the first slice runs end-to-end.

## Principles

1. The model chooses the work; the runtime enforces permissions and records outcomes.
2. User-visible claims must be backed by tests or an actual run.
3. Project context is selected for relevance; never blindly inject the entire repository or plan on every turn.
4. Tools fail visibly and safely. Ambiguous edits must not silently apply.
5. Provider and tool capabilities are explicit; no implied compatibility.
6. No telemetry by default; no silent update, background service, or access to secrets.

## Development status

Scaffold started. No provider request or end-to-end coding session has been verified yet. See `PRODUCT.md` and `docs/architecture.md` for the current requirements and design.
