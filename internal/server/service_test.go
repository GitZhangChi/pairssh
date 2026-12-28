package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/config"
	"golang.org/x/crypto/ssh"
)

// HelperTimeout allows for test process startup, which can take tens of
// seconds on Windows. Post-cancellation checks keep their own short bounds.
const HelperTimeout = 90 * time.Second

// Model a peer that has stopped reading: the SSH output writer cannot
// return until the transport closes, even after the child has exited.
type stalledChannel struct {
	ssh.Channel
	output io.Writer
	cancel context.CancelCauseFunc
}

func (c *stalledChannel) Read([]byte) (int, error) { return 0, io.EOF }
func (c *stalledChannel) Stderr() io.ReadWriter    { return c }
func (c *stalledChannel) Write(p []byte) (int, error) {
	c.cancel(context.DeadlineExceeded)
	return c.output.Write(p)
}

func testService(t *testing.T, test string) config.Service {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "echo.fixture")
	if err := os.WriteFile(script, nil, 0600); err != nil {
		t.Fatal(err)
	}
	return config.Service{
		Program: exe, Args: []string{"-test.run=^" + test + "$", "--"},
		Script: script, SHA256: fmt.Sprintf("%x", sha256.Sum256(nil)),
	}
}

func TestServiceTimeoutUnblocksOutput(t *testing.T) {
	service := testService(t, "TestEchoProcess")
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	ch := &stalledChannel{output: conn, cancel: cancel}
	done := make(chan int, 1)
	go func() { done <- runService(ctx, conn, ch, service) }()
	select {
	case <-ctx.Done():
	case <-time.After(HelperTimeout):
		t.Fatal("child did not produce output")
	}
	select {
	case code := <-done:
		if code == 0 {
			t.Fatal("timed-out service succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("service still waiting on the blocked output stream after timeout")
	}
}

// The service exits, leaving a descendant with both output handles open.
// A separate loopback connection keeps the descendant alive until cleanup.
func TestPipeHolderProcess(t *testing.T) {
	if len(os.Args) < 5 || os.Args[1] != "-test.run=^TestPipeHolderProcess$" || os.Args[2] != "--" {
		return
	}
	if len(os.Args) == 5 {
		child := exec.Command(os.Args[0], append(os.Args[1:], "hold")...)
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	conn, err := net.DialTimeout("tcp4", os.Args[4], 10*time.Second)
	if err != nil {
		os.Exit(1)
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, _ = io.Copy(io.Discard, conn)
	os.Exit(0)
}

func TestServiceTimeoutWithInheritedPipes(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	service := testService(t, "TestPipeHolderProcess")
	service.After = []string{listener.Addr().String()}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	transport, peer := net.Pipe()
	defer transport.Close()
	defer peer.Close()
	ch := &stalledChannel{output: io.Discard, cancel: cancel}
	done := make(chan int, 1)
	go func() { done <- runService(ctx, transport, ch, service) }()
	// Both the service and the descendant must start before this signal.
	_ = listener.SetDeadline(time.Now().Add(2 * HelperTimeout))
	holder, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	cancel(context.DeadlineExceeded)
	select {
	case code := <-done:
		if code == 0 {
			t.Fatal("inherited output pipes masked the timeout")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("service waited for a descendant to release its output pipes")
	}
}
