.PHONY: test build fmt

test:
	go test -tags gotreesitter_no_copyleft ./...

build:
	go build -tags gotreesitter_no_copyleft ./cmd/mrcode

fmt:
	gofmt -w ./cmd ./internal
