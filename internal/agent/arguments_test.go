package agent

import (
	"encoding/json"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"strings"
	"testing"
)

func TestWholeNumbersAreReadAsWhole(t *testing.T) {
	for in, want := range map[string]string{
		`{"limit":50.0,"offset":1.00}`:         `{"limit":50,"offset":1}`,
		`{"a":[{"n":-3.0}],"b":1.50}`:          `{"a":[{"n":-3}],"b":1.50}`,
		`{"text":"version 2.0 <b>","n":1.25}`:  `{"text":"version 2.0 <b>","n":1.25}`,
		`{"big":12345678901234567890,"n":1.5}`: `{"big":12345678901234567890,"n":1.5}`,
		`{"cut":1.0`:                           `{"cut":1.0`,
	} {
		if got := string(wholeNumbers(json.RawMessage(in))); got != want {
			t.Errorf("%s became %s", in, got)
		}
	}
}

// Models write a call the way other agents' tools take it. It is read as this
// tool declares it, and what cannot be placed stays as it was sent.
func TestACallIsReadAsItsToolDeclaresIt(t *testing.T) {
	takes := provider.ToolSpec{Name: "x", Parameters: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"path": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer"}, "all": map[string]any{"type": "boolean"},
		"pattern": map[string]any{"type": "boolean"}, "cursor": map[string]any{"type": []string{"string", "null"}},
		"paths": map[string]any{"type": "array"}, "args": map[string]any{"type": "array"}}}}
	for in, want := range map[string]string{
		`{"file_path":"a.go","offset":"2"}`:    `{"offset":2,"path":"a.go"}`,
		`{"Path":"a.go","replace_all":"True"}`: `{"all":true,"path":"a.go"}`,
		`{"paths":"a.go"}`:                     `{"paths":["a.go"]}`,
		`{"paths":"[\"a\",\"b\"]"}`:            `{"paths":["a","b"]}`,
		`{"args":"-n 5"}`:                      `{"args":"-n 5"}`,
		`{"path":7,"all":null}`:                `{"path":"7"}`,
		`{"path":"a.go","file":"b.go"}`:        `{"path":"a.go","file":"b.go"}`,
		`{"cursor":null,"offset":"007"}`:       `{"cursor":null,"offset":7}`,
		`{"all":"yes","glob":"*.go"}`:          `{"all":true,"glob":"*.go"}`,
		`{"offset":"soon"}`:                    `{"offset":"soon"}`,
	} {
		if got := string(asDeclared(takes, json.RawMessage(in))); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	if said := notTaken(takes, json.RawMessage(`{"path":"a","cwd":"b"}`)); !strings.Contains(said, "Not used: cwd") {
		t.Errorf("an unused field was not named: %q", said)
	}
	if said := notTaken(takes, json.RawMessage(`{"path":"a","Path":"b"}`)); !strings.Contains(said, "Sent twice") {
		t.Errorf("one field sent twice was not named: %q", said)
	}
	for _, in := range []string{`{"path":"a","content":"b","append":true}`, `{"path":"a"}`} {
		if ValidateFileCall("write_file", json.RawMessage(in)) == nil {
			t.Errorf("%s would have written the whole file", in)
		}
	}
}
