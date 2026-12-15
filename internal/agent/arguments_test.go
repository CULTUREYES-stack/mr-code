package agent

import (
	"encoding/json"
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
