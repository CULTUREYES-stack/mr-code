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

// A change that lacks a part is refused by name, before anyone is asked.
func TestAnEditThatLacksAPartIsRefused(t *testing.T) {
	for _, c := range []struct{ tool, sent, want string }{
		{"edit_file", `{"path":"a","old":"x","new":""}`, ""}, {"edit_file", `{"path":"a","old":"x","new":"y","all":true}`, ""},
		{"write_file", `{"path":"a","content":""}`, ""}, {"read_file", `{}`, ""},
		{"edit_file", `{"old":"x","new":"y"}`, "needs path"}, {"edit_file", `{"path":"a","new":"y"}`, "needs path, old"},
		{"edit_file", `{"path":"a","old":"x"}`, "and new"}, {"edit_file", `{"path":"a","old":"x","new":"y","all":"yes"}`, "all (boolean)"},
		{"edit_file", `{"path":"a","old":"x","new":"y","line":3}`, "has no line"}, {"write_file", `{"path":"a"}`, "needs content"},
	} {
		err := ValidateFileCall(c.tool, []byte(c.sent))
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v", c.tool, c.sent, err)
		}
	}
}
