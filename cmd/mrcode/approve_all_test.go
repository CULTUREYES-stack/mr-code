package main

import "context"

// approveAll stands in for an owner who says yes to every step but one:
// widening what the open plan may change.
func approveAll(_ context.Context, action, _ string) (bool, error) {
	return action != scopeAction, nil
}
