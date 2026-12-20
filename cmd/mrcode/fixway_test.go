package main

import (
	"strings"
	"testing"
)

func TestBeginRuleCarriesTheFixWay(t *testing.T) {
	m, _ := workerModel(t, "")
	rule := m.beginRule()
	for _, want := range []string{"A fix or an edit to what already works", "Find it first", "touching only those files", "walks only the part it changed"} {
		if !strings.Contains(rule, want) {
			t.Fatalf("begin rule lacks %q:\n%s", want, rule)
		}
	}
}
