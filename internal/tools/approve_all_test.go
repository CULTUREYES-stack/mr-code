package tools

import "context"

// approveAll stands in for an owner who says yes to every step.
func approveAll(context.Context, string, string) (bool, error) { return true, nil }
