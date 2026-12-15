package tools

import (
	"path/filepath"
	"testing"
)

func TestPlainCommand(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my app")
	p := &Project{Root: root}
	for command, want := range map[string]string{
		`cd "` + root + `" && go test ./...`: "go test ./...",
		`cd '` + root + `' && a && b | c`:    "a && b | c",
		`cd . && make`:                       "make",
		`cd "` + root + `/sub" && make`:      `cd "` + root + `/sub" && make`,
		`cd .. && make`:                      `cd .. && make`,
		`cd "` + root + `"; make`:            `cd "` + root + `"; make`,
		`cd "` + root + `" || rm -rf x`:      `cd "` + root + `" || rm -rf x`,
		`cd $HOME && make`:                   `cd $HOME && make`,
		`make && cd "` + root + `" && make`:  `make && cd "` + root + `" && make`,
		`go test ./...`:                      `go test ./...`,
	} {
		if got := p.PlainCommand(command); got != want {
			t.Errorf("%s: got %s, want %s", command, got, want)
		}
	}
}
