package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/GitZhangChi/pairssh/internal/config"
	"golang.org/x/crypto/ssh"
)

// The client selects a registered subsystem by name only. Neither a program
// path, flags, script bytes nor environment overrides can come from a peer.
func runService(ctx context.Context, transport io.Closer, ch ssh.Channel, s config.Service) int {
	if !verifiedScript(s) {
		return writeError(ch.Stderr(), errors.New("子系统文件校验失败"))
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Minute)
	defer cancel()
	args := append(append([]string{}, s.Args...), s.Script)
	args = append(args, s.After...)
	cmd := exec.CommandContext(ctx, s.Program, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return 1
	}
	defer in.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 1
	}
	defer stdout.Close()
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return 1
	}
	defer stderr.Close()

	// A descendant may hold the write ends after the child exits. Interrupt
	// reads on cancellation, without imposing a short drain limit on slow peers.
	stop := context.AfterFunc(ctx, func() {
		// SSH writes blocked on the peer's receive window need a transport close.
		if context.Cause(ctx) == context.DeadlineExceeded {
			_ = transport.Close()
		}
		_ = stdout.Close()
		_ = stderr.Close()
	})
	defer stop()
	if err = cmd.Start(); err != nil {
		return writeError(ch.Stderr(), errors.New("子系统无法启动"))
	}
	go func() { _, _ = io.Copy(in, ch); _ = in.Close() }()
	// Wait closes the pipes, so drain both streams concurrently before calling it.
	diag := make(chan error, 1)
	go func() { diag <- copyOutput(ch.Stderr(), stderr) }()
	outErr := copyOutput(ch, stdout)
	diagErr := <-diag
	err = cmd.Wait()
	if ctx.Err() != nil {
		return 1
	}
	if err != nil {
		var e *exec.ExitError
		if errors.As(err, &e) && e.ExitCode() > 0 && e.ExitCode() < 256 {
			return e.ExitCode()
		}
		return 1
	}
	if outErr != nil || diagErr != nil {
		return 1
	}
	return 0
}

func copyOutput(dst io.Writer, src io.ReadCloser) error {
	_, err := io.Copy(dst, src)
	// If the peer disappears, don't leave the child blocked in a write.
	_ = src.Close()
	return err
}

func verifiedScript(s config.Service) bool {
	st, err := os.Lstat(s.Script)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return false
	}
	f, err := os.Open(s.Script)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 4<<20+1))
	return err == nil && n == st.Size() && hex.EncodeToString(h.Sum(nil)) == s.SHA256
}
