# Contributing to Mr. Code

Thank you for helping. Bugs, ideas and fixes are all welcome.

**Tell us first.** Every change starts as an issue. The main code is changed only by the maintainer.

## Report a bug

Open an [issue](https://github.com/CULTUREYES-stack/mr-code/issues/new/choose) with the **Bug** form:

- Your version (`mrcode --version`), your operating system, and your provider and model.
- What you did, step by step, what you expected, and what happened.
- Leave out API keys, code you cannot share, and private tool output.

## Suggest an idea

Use the **Idea** form: what you want to do, and how it would help.

## Send a fix

- Open an issue first and wait for a yes on it. A pull request without one is closed.
- Mr. Code has its own way of working: a locked plan, one Main, checks he runs himself. A fix keeps that way, also when another tool or agent would do it differently.
- If an agent wrote the change, say so, and read every line yourself before you send it.
- One change for one thing, in a fork and a branch of its own.
- You need Go 1.27.5 or newer. Build with `go build -tags gotreesitter_no_copyleft ./cmd/mrcode`: the tag leaves out four grammars with licenses that bind what is built with them.
- `go vet ./...` and `go test ./...` pass with that tag; `export GOFLAGS=-tags=gotreesitter_no_copyleft` sets it for all of them. Anything new comes with a test.
- Say in the pull request what changed and why.

A security problem goes to [SECURITY.md](SECURITY.md), never into a public issue.

Mr. Code is released under the [PolyForm Noncommercial License 1.0.0](LICENSE).
