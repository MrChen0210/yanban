//go:build !windows

package main

import "errors"

func providerProtect([]byte, bool) ([]byte, error) {
	return nil, errors.New("secure storage not available on this platform")
}
