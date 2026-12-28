//go:build !windows

package main

import (
	"errors"
	"syscall"
)

func isUnavailable(err error) bool { return errors.Is(err, syscall.EADDRNOTAVAIL) }
