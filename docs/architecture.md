# Architecture Notes

**Status:** Initial design for a clean-start Go CLI. Keep contracts small and validate them through the first vertical slice; this is not a commitment to a heavyweight framework.

## Control flow

The agent loop is model-led. It sends relevant conversation/project context plus the currently available tool schemas to a provider, receives text and/or tool calls, asks the runtime to validate and authorize each call, executes authorized tools, records structured results, and returns those results to the model. The model can stop, ask the owner, inspect more, edit, run checks, or take another reasonable step. No fixed plan/build/test state machine is imposed.

The runtime exposes lightweight workflow signals: project root, Git state, active changes, session/run identifiers, last tool outcomes, pending approvals, cancellation, and provider/tool capability status. Signals inform decisions; they do not dictate the next action.

## Components and boundaries

- **CLI/TUI:** command parsing, interaction, streamed rendering, approval UX, cancellation, session selection. Keep plain terminal operation viable.
- **Session store:** append-only events for user/assistant messages, tool calls/results, approvals, provider usage, and run status. Store under the user config/data directory with restrictive permissions; redact secrets before persistence. Define schema versioning and tolerate incomplete final records.
- **Agent loop:** provider-neutral orchestration. Enforce iteration/time limits as resource controls, surface stop reasons, and support context compaction without losing audit-relevant tool outcomes.
- **Provider adapter:** request/stream parsing, capability declaration, cancellation, errors and usage. Begin with the OpenAI-compatible Chat Completions shape; do not claim every vendor's endpoint is interchangeable.
- **Tool registry:** typed schemas, strict argument decoding, validation, authorization hook, execution timeout/cancellation, and structured result/error. Namespaced tools avoid collisions.
- **Project context:** root detection, ignore-aware file discovery, instruction-file loading with size limits, targeted search/read, Git metadata. Context is task-relevant and inspectable; no indiscriminate full-repo injection.
- **Policy/approvals:** capability-based authorization for reads, writes, process execution, network and extension calls. Default-deny unknown capabilities. Owner approval is a runtime decision, not an LLM vote.
- **Execution backend:** command runner and later platform-specific sandbox. Report actual cwd/environment and enforcement level. No false sandbox claims.
- **Extensions:** future MCP and skills adapters use the same registry/policy/event path as built-in tools. Discovery is non-blocking; connection health and trust are visible.

## Tool-call lifecycle

1. Parse provider event and assemble a complete tool call; reject malformed/incomplete calls.
2. Decode against a declared schema with size and type limits.
3. Validate paths/command policy; produce a clear approval request when required.
4. On owner approval, execute with cancellation and timeout; otherwise record denial without execution.
5. Record structured result and timing, redact secrets, and return it to the model.
6. Render the lifecycle to the owner. Persist each event so interruption is recoverable.

## Security invariants

- Resolve paths under an explicit project root and check symlink resolution at use time. Writes use safe atomic replacement where possible.
- Never execute model-supplied shell commands silently. Approval UX displays exact command and working directory. Later policies may allow narrowly scoped commands after owner configuration.
- Never pass secrets to model context or subprocesses unless explicitly configured for a particular integration.
- Bound provider response size, tool arguments, output capture, recursion/turns, and subprocess runtime.
- Cancellation propagates to HTTP streams and child processes; UI must not wait forever for a closed stream.
- Session storage is local, permission-restricted, and secret-redacted. Export is explicit.

## First implementation order (sequencing, not agent workflow)

Build the contracts and tests together: config/provider client and mock-server stream test; event/session storage; tool registry and authorization; project-safe read/search/edit tools; command approval and cancellation; CLI interaction; then end-to-end run and diagnostics. Reorder as implementation evidence demands. This sequence is for building the product, not a workflow imposed on its model.

## Decisions to record when tested

- Provider protocol edge cases (tool streaming, finish reasons, usage, retries, timeout).
- Session format and migration rules.
- Terminal rendering and signal behavior on supported OS/terminal combinations.
- Filesystem symlink and atomic-write semantics per platform.
- Whether a sandbox backend is available and what it actually prevents.
