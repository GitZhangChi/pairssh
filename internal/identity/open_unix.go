//go:build unix

package identity

import "syscall"

// A symlink or FIFO substituted after Lstat must not redirect or block Open.
const readFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
