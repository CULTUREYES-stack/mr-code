# Independent field notes: coding-agent design evidence

**Collected:** 2026-12-04. This is a small, deliberately diverse sample of public developer reports and fixes—not a representative survey, leaderboard, or proof of prevalence. A reported issue is evidence of one reported failure; a maintainer reproduction/fix is stronger evidence for that specific mechanism. All source links remain attached for audit.

## Confirmed concrete fix: MCP startup blocking in oh-my-pi

Issue: https://github.com/can1357/oh-my-pi/issues/2100
Fix: https://github.com/can1357/oh-my-pi/pull/2140

A user reported a >25 s startup while many MCP servers connected. The report included session/log timing: about 30.282 s until model-ready, a 30 s timeout from one server, and other failed server connections. A maintainer reproduced the delay with a server whose initialization never returned. Root cause: a fallback `Promise.allSettled` awaited pending servers without cached tools, defeating an intended 250 ms startup race. The fix removed that wait and let background completion register tools later; a regression test was included, and the maintainer reported startup returning in ~250 ms.

**Specific design lesson:** readiness of the interactive agent should not be blocked by every optional extension. Bound startup work, show per-server states, keep discovery asynchronous, and test slow/hung/failed/late servers. This finding comes from a specific issue and fix, not from copying the project's implementation or architecture.

## Cross-project MCP reports: Hermes

Search leads:
- MCP tools systematically absent in TUI sessions: https://github.com/NousResearch/Hermes-Agent/issues/47121
- MCP tools discovered but not exposed in TUI mode: https://github.com/NousResearch/Hermes-Agent/issues/41625
- MCP tool timeout reportedly leaves a server's tools unavailable: https://github.com/NousResearch/hermes-agent/issues/88661
- Search also surfaced tools hidden when tool-search configuration is enabled: https://github.com/NousResearch/hermes-agent/issues/73739

These are issue reports; I have not yet opened and independently verified their full reproduction, current status, or fix. Do not treat search snippets as established findings. They suggest test cases: extension discovery must reach every interface/session mode, late discovery must update the running agent, and one tool timeout should not silently remove all sibling tools without a clear health state.

## Turn lifecycle and command results: Codex

Search leads:
- Turn marked complete although follow-up work remains: https://github.com/openai/codex/issues/27352
- Completed Windows command output reportedly not surfaced: https://github.com/openai/codex/issues/20874
- UI remains in a thinking state after tool calls completed: https://github.com/openai/codex/issues/24850

These are reports, not verified general defects. They motivate explicit run states and tests for process exit, output persistence, pending model turns, cancellations, and UI synchronization. The invariant should be: a displayed “done” state corresponds to a recorded terminal run state and all started tool processes have an outcome or an explicit unresolved/interrupted status.

## Context compaction and session continuity: Claude Code reports

Search surfaced reports of compaction hangs and context/usage surprises, including https://github.com/anthropics/claude-code/issues/19567 and https://github.com/anthropics/claude-code/issues/64589. I have not yet verified current status or reproduction. Treat these as hypotheses to investigate, not proof of a systematic product flaw. Design implications to test: compaction should be cancellable, preserve a durable event history, make what was summarized inspectable, and never silently duplicate or discard tool outcomes.

## Terminal UX reports

Prior search surfaced reports of flicker, excessive scrolling, and multiplexer/IDE-terminal instability in coding CLIs. Those are leads, not measured prevalence. Acceptance testing should cover scrollback, selection/copy, paste, resize, narrow widths, Unicode, SSH/tmux, and Ctrl-C; avoid full-screen redraw strategies until tested on target terminals.

## What this evidence does and does not justify

It supports designing observable lifecycle, fault isolation, fast interactive readiness, late extension registration, cancellable operations, durable tool results, and real terminal tests. It does **not** prove which language, UI framework, provider protocol, agent-loop design, or multi-model strategy is best. Nor does it justify copying another project's internal structure. The implementation should take the failure mode seriously, express it through Mr. Code's own interfaces, and add its own regression test.

## Next research pass

Before freezing the spec, open and inspect the Hermes and Codex issues above, check whether maintainers fixed them, read linked changes/tests, and look for counterexamples. Record each item as `observed report`, `reproduced`, `fixed upstream`, or `independently tested in Mr. Code`; never collapse these evidence levels.
