# Mr. Code

Mr. Code is a model-led terminal coding agent. It runs in the current project directory, gives a model project tools and workflow signals, and lets the model decide the next action. The runtime enforces approval for file writes and shell commands.

## Status

Early functional release candidate—not feature-equivalent to Claude Code, Hermes, or OpenCode. Current support: OpenAI-compatible Chat Completions streaming/tool calls, project file list/read/search, approval-gated writes and shell commands. Persistent sessions, MCP, skills, Git workflows, additional native provider protocols, strong OS sandboxing, and extensive platform testing remain future work. Mock tests do not prove live-provider compatibility.

## Install (macOS/Linux)

Install or update to the latest stable GitHub release (the installer verifies the archive checksum):

```sh
curl -fsSL https://raw.githubusercontent.com/culturesouq/mr-code/main/scripts/install.sh | sh
```

The same command installs or updates the binary at `~/.local/bin/mrcode` by default; it does not reinstall the agent's configuration or touch project files. It verifies the published SHA-256 checksum before replacing the executable. To inspect first, download `scripts/install.sh` and read it before running. Set `MRCODE_INSTALL_DIR` to change the location. Ensure that directory is on `PATH`.

To update an existing installation explicitly:

```sh
curl -fsSL https://raw.githubusercontent.com/culturesouq/mr-code/main/scripts/update.sh | sh
```

Updates are **manual and owner-initiated**. Mr. Code does not check in the background, install updates silently, or self-update while running. Use `MRCODE_VERSION=v0.1.1` with either script to install a specific release.

To uninstall the binary installed in `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/culturesouq/mr-code/main/scripts/uninstall.sh | sh
```

The macOS/Linux installer path is tested against the current public release when a release is available. Windows has a PowerShell installer; it is not currently checksum-verifying and is not release-verified.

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
