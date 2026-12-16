package main

import "context"

// approveAll stands in for an owner who says yes to every step.
func approveAll(_ context.Context, action, _ string) (bool, error) {
	return action != scopeAction, nil
}
