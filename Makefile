.PHONY: test build fmt

test:
	go test ./...

build:
	go build ./cmd/mrcode

fmt:
	gofmt -w ./cmd ./internal
