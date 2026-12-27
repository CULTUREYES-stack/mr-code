package tools

import (
	"strings"
	"testing"
)

// A no is the owner's only when an owner said it.
func TestANoSaysWhoseItIs(t *testing.T) {
	p := &Project{}
	if got := p.Denied("command"); got != "Owner denied command" {
		t.Fatal(got)
	}
	p.Unanswered.Store(true)
	if got := p.Denied("command"); strings.Contains(got, "denied") || !strings.Contains(got, "nobody is here") {
		t.Fatal(got)
	}
	var none *Project
	if got := none.Denied("command"); got != "Owner denied command" {
		t.Fatal(got)
	}
}
