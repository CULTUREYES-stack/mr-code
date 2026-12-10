package main

import (
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// contradiction reports whether a proposed step goes against a decision already
// approved in the spec. When it does, the work stops and the owner sees it. It
// is never worked around and never quietly expands the plan.
//
// The check is deliberately plain: it looks for a decision the step would
// violate by negation, not by word-matching alone. A step that agrees with the
// decision passes, so ordinary work is never stopped.
func contradiction(step string, decisions ...string) (bool, string) {
	step = strings.ToLower(strings.TrimSpace(step))
	if step == "" {
		return false, ""
	}
	for _, raw := range decisions {
		decision := strings.ToLower(strings.TrimSpace(raw))
		if decision == "" {
			continue
		}
		// A decision stated as "no X" or "without X" is violated by a step that
		// asks for X.
		for _, negative := range []string{"no ", "without ", "never "} {
			at := strings.Index(decision, negative)
			if at < 0 {
				continue
			}
			subject := strings.TrimSpace(decision[at+len(negative):])
			if i := strings.IndexAny(subject, ",.;"); i >= 0 {
				subject = subject[:i]
			}
			for _, word := range strings.Fields(subject) {
				if len(word) < 4 {
					continue
				}
				if strings.Contains(step, word) {
					return true, "this step goes against an approved decision: " + raw +
						"\nNothing was changed. Change the decision in the spec, or choose a different step."
				}
			}
		}
	}
	return false, ""
}

// specDecisions returns the approved decisions that the work must respect.
func specDecisions(s spec.Spec) []string {
	var out []string
	for _, t := range s.Tasks {
		if t.Scope != "" {
			out = append(out, t.Scope)
		}
	}
	return out
}
