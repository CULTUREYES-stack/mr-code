# Provider integration status

## Current provider

Mr. Code currently implements the OpenAI-compatible Chat Completions streaming shape. This is a protocol adapter, not a guarantee that every provider advertising compatibility supports streaming tool calls identically. Each target endpoint needs contract tests and, before being advertised as tested, an owner-approved live request.

## OpSoul

The API reference supplied in chat describes `/v1/chat` as a single-message chat endpoint with optional conversation identifiers. The reference does not document streaming model output, function/tool calling, or the tool-result round trip required for the model to operate Mr. Code's tools. Therefore OpSoul is not currently a coding-agent provider. It could be a separate advisor integration, but source code should not be sent until user consent, service-side retention, and privacy behavior are explicit.

## Credentials

Never commit, embed in the distributed client, log, or pass credentials as command-line arguments. Use environment variables or an OS credential store. A key shared in chat is considered exposed and must be rotated before use. A hosted service must keep its upstream key server-side, authenticate/rate-limit users, document quotas and data handling, and must not expose private upstream credentials to clients.

## Adding a provider

Implement the `internal/provider.Provider` interface in a dedicated adapter. Add mock contract tests covering authentication construction (fake credentials only), streamed text, multiple streamed tool-call fragments, finish/usage events, error redaction, cancellation, and the provider's exact tool-result message shape. Verify behavior against official current docs. Mark live compatibility only after an explicitly approved real request and tool round trip.
