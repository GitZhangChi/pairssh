package main

import (
	"errors"
	"syscall"
)

func isUnavailable(err error) bool { return errors.Is(err, syscall.Errno(10049)) }
