# Contributing to Mr. Code

Thank you for helping. Bugs, ideas and fixes are all welcome.

## Report a bug

Open an [issue](https://github.com/CULTUREYES-stack/mr-code/issues/new/choose) with the **Bug** form:

- Your version (`mrcode --version`), your operating system, and your provider and model.
- What you did, step by step, what you expected, and what happened.
- Leave out API keys, code you cannot share, and private tool output.

## Suggest an idea

Use the **Idea** form: what you want to do, and how it would help.

## Send a fix

- One change for one thing, in a fork and a branch of its own.
- You need Go 1.25 or newer. Build with `go build -tags gotreesitter_no_copyleft ./cmd/mrcode`: the tag leaves out four grammars with licenses that bind what is built with them.
- `go vet ./...` and `go test ./...` pass with that tag; `export GOFLAGS=-tags=gotreesitter_no_copyleft` sets it for all of them. Anything new comes with a test.
- Say in the pull request what changed and why.

Mr. Code is released under the [PolyForm Noncommercial License 1.0.0](LICENSE).
