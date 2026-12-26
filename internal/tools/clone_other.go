//go:build !darwin && !linux

package tools

import "errors"

func cloneFile(string, string) error { return errors.ErrUnsupported }
