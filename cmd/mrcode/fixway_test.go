package main

import (
	"strings"
	"testing"
)

func TestBeginRuleCarriesTheFixWay(t *testing.T) {
	m, _ := workerModel(t, "")
	rule := m.beginRule()
	for _, want := range []string{"When it goes straight to a short plan", "names the cause", "touching only those files", "walks only the part it changed"} {
		if !strings.Contains(rule, want) {
			t.Fatalf("begin rule lacks %q:\n%s", want, rule)
		}
	}
}
