//go:build !linux

package tools

import "testing"

// ownerAnswers is for Linux desktops that ask in a window of their own.
func ownerAnswers(*testing.T) {}

func showTree(*testing.T) {}
