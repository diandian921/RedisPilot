//go:build !linux && !darwin && !windows

package app

import "errors"

func swapConfig(staged, path string) (string, error) {
	return "", errors.New("safe config exchange unavailable on this platform")
}
