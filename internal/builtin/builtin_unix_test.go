//go:build unix

package builtin

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestRejectSpecialFiles(t *testing.T) {
	root := t.TempDir()
	s := openSession(t, root)
	pipe := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	if fs, err := New(pipe); err == nil {
		fs.Close()
		t.Fatal("accepted FIFO as root")
	}
	reject(t, s, "cat pipe", 1)
	reject(t, s, "ls pipe", 1)
	reject(t, s, "cd pipe", 1)
	write(t, root, "invalid\nname", "")
	reject(t, s, "ls", 1)
}
