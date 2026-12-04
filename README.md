# Mr. Code

Mr. Code is a model-led terminal coding agent. It runs in the current project directory, gives a model project tools and workflow signals, and lets the model decide the next action. The runtime enforces approval for file writes and shell commands.

## Status

Early functional release candidate—not feature-equivalent to Claude Code, Hermes, or OpenCode. Current support: OpenAI-compatible Chat Completions streaming/tool calls, project file list/read/search, approval-gated writes and shell commands. Persistent sessions, MCP, skills, Git workflows, additional native provider protocols, strong OS sandboxing, and extensive platform testing remain future work. Mock tests do not prove live-provider compatibility.

## Install (macOS/Linux)

After a tagged GitHub release is published:

```sh
curl -fsSL https://raw.githubusercontent.com/culturesouq/mr-code/main/scripts/install.sh | sh
```

The installer downloads a prebuilt archive from the public release. To inspect first, download `scripts/install.sh` from the repository and read it before running. It installs to `~/.local/bin` by default; set `MRCODE_INSTALL_DIR` to change this. Ensure that directory is on `PATH`.

To uninstall the binary installed in `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/culturesouq/mr-code/main/scripts/uninstall.sh | sh
```

The installer is not ready until a release exists and a clean-machine install is verified. Windows has a PowerShell script, but Windows installation is not yet release-verified.

## Configure and run

```sh
export MR_CODE_MODEL='your-model-id'
export MR_CODE_API_KEY='your-provider-key'
# Optional endpoint; defaults to https://api.openai.com/v1
export MR_CODE_BASE_URL='https://your-provider.example/v1'
mrcode
```

Start from a disposable repository first. Approve only commands you understand: an approved shell command runs with your OS-user privileges. Mr. Code is not an OS sandbox. Use `mrcode --help` for available CLI commands.

## Build from source

Requires Go 1.24+:

```sh
git clone https://github.com/culturesouq/mr-code.git
cd mr-code
go test ./...
go test -race ./...
go vet ./...
go build -o ./mrcode ./cmd/mrcode
```

## Provider configuration

`MR_CODE_MODEL` and `MR_CODE_API_KEY` are required. `MR_CODE_BASE_URL` is optional. `OPENAI_MODEL`, `OPENAI_API_KEY`, and `OPENAI_BASE_URL` are accepted as fallbacks. Never commit credentials. OpSoul is not wired into the coding loop: its provided API reference does not specify streamed tool calls.

See `PRODUCT.md`, `docs/architecture.md`, `RESEARCH.md`, and `PROVIDER_INTEGRATION.md` for product requirements and design.
