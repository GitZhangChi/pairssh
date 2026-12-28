package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/server"
)

const timeout = 10 * time.Second

type loopback struct {
	reader, operator config.Config
	stop             func()
}

func device(t testing.TB, name, address string) (config.Config, config.Peer) {
	t.Helper()
	c := config.Config{Name: name, Address: address, Dir: t.TempDir(), Share: t.TempDir()}
	keys, err := config.Init(c.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return c, config.Peer{Keys: keys, Address: address}
}

func start(t testing.TB) loopback {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	host, hostPeer := device(t, "host", l.Addr().String())
	reader, readerPeer := device(t, "reader", "127.0.0.1:31001")
	operator, operatorPeer := device(t, "operator", "127.0.0.1:31002")
	host.Peers = map[string]config.Peer{reader.Name: readerPeer, operator.Name: operatorPeer}
	reader.Peers = map[string]config.Peer{host.Name: hostPeer}
	operator.Peers = map[string]config.Peer{host.Name: hostPeer}

	dir := filepath.Join(host.Share, "临时 目录")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "示例.txt"), []byte("正文"), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(host.Dir, "echo.fixture")
	content := []byte("local integration test")
	if err := os.WriteFile(marker, content, 0600); err != nil {
		t.Fatal(err)
	}
	echo := config.Service{
		Program: exe, Args: []string{"-test.run=^TestEchoProcess$", "--"},
		Script: marker, SHA256: fmt.Sprintf("%x", sha256.Sum256(content)),
		Allow: []string{operator.Name},
	}
	fail := echo
	fail.After = []string{"fail"}
	host.Services = map[string]config.Service{"echo": echo, "fail": fail}

	s, err := server.New(&host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ctx, l)
		close(done)
	}()
	stop := func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(timeout):
			t.Fatal("server did not drain its connections")
		}
	}
	t.Cleanup(stop)
	return loopback{reader, operator, stop}
}

func dial(t *testing.T, ctx context.Context, cfg config.Config) *client.Client {
	t.Helper()
	c, err := client.Dial(ctx, &cfg, "host", timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func run(t *testing.T, c *client.Client, cmd, want string, code int) {
	t.Helper()
	var out, diag bytes.Buffer
	status, err := c.Run(cmd, &out, &diag, timeout)
	if err != nil || status != code || out.String() != want || (diag.Len() == 0) != (code == 0) {
		t.Fatalf("%q: status=%d err=%v stdout=%q stderr=%q", cmd, status, err, out.String(), diag.String())
	}
}

func TestConnectionState(t *testing.T) {
	h := start(t)
	c := dial(t, t.Context(), h.reader)
	run(t, c, "pwd", "/\n", 0)
	run(t, c, "cd 临时 目录", "", 0)
	run(t, c, "pwd", "/临时 目录\n", 0)
	run(t, c, "cat missing", "", 1)
	run(t, c, "exec cmd", "", 2)
	run(t, c, "cat 示例.txt", "正文", 0)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := dial(t, t.Context(), h.reader)
	run(t, fresh, "pwd", "/\n", 0)
	h.stop()
	if code, err := fresh.Run("pwd", io.Discard, io.Discard, timeout); err == nil || code != 255 {
		t.Fatalf("command after shutdown: status=%d err=%v", code, err)
	}
}

func TestPairingRequired(t *testing.T) {
	h := start(t)
	wrongHost, wrongClient, unknown := h.reader, h.reader, h.reader
	peer := wrongHost.Peers["host"]
	other, err := config.Init(h.operator.Dir)
	if err != nil {
		t.Fatal(err)
	}
	peer.Host = other.Host
	wrongHost.Peers = map[string]config.Peer{"host": peer}
	wrongClient.Dir = h.operator.Dir
	unknown.Name = "unpaired"
	for name, cfg := range map[string]config.Config{
		"wrong host key": wrongHost, "wrong client key": wrongClient, "unknown name": unknown,
	} {
		t.Run(name, func(t *testing.T) {
			if err := cfg.Validate(); err != nil {
				t.Fatalf("invalid test configuration: %v", err)
			}
			if c, err := client.Dial(t.Context(), &cfg, "host", timeout); err == nil {
				_ = c.Close()
				t.Fatal("unexpected authentication success")
			}
		})
	}
	run(t, dial(t, t.Context(), h.reader), "echo ok", "ok\n", 0)
}

// The server starts this test executable with fixed arguments. Only the
// subprocess handles binary stdin and exits before the test runner prints PASS.
func TestEchoProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[1] != "-test.run=^TestEchoProcess$" ||
		os.Args[2] != "--" || filepath.Base(os.Args[3]) != "echo.fixture" {
		return
	}
	if len(os.Args) == 5 && os.Args[4] == "fail" {
		// Fill stderr before stdout so a sequential pipe reader would deadlock.
		_, _ = os.Stderr.Write(bytes.Repeat([]byte{0, 0xff}, 1<<18))
		_, _ = os.Stdout.WriteString("tail")
		os.Exit(7)
	}
	fmt.Fprintln(os.Stderr, "ready")
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestSubsystem(t *testing.T) {
	h := start(t)
	reader := dial(t, t.Context(), h.reader)
	if code, err := reader.Service("echo", bytes.NewReader(nil), io.Discard, io.Discard, timeout); err == nil || code != 255 {
		t.Fatalf("unauthorized subsystem: status=%d err=%v", code, err)
	}
	run(t, reader, "pwd", "/\n", 0)

	operator := dial(t, t.Context(), h.operator)
	data := bytes.Repeat([]byte{0, 0xff, '\r', '\n', 0x1b}, 1<<19)
	var out, diag bytes.Buffer
	code, err := operator.Service("echo", bytes.NewReader(data), &out, &diag, server.HelperTimeout)
	if err != nil || code != 0 || !bytes.Equal(data, out.Bytes()) || diag.String() != "ready\n" {
		t.Fatalf("binary stream: status=%d err=%v size=%d stderr=%q", code, err, out.Len(), diag.String())
	}
	out.Reset()
	diag.Reset()
	code, err = operator.Service("fail", bytes.NewReader(nil), &out, &diag, server.HelperTimeout)
	if err != nil || code != 7 || out.String() != "tail" || !bytes.Equal(diag.Bytes(), bytes.Repeat([]byte{0, 0xff}, 1<<18)) {
		t.Fatalf("nonzero exit: status=%d err=%v stdout=%d stderr=%d", code, err, out.Len(), diag.Len())
	}
	run(t, operator, "pwd", "/\n", 0)
}

type cancelOnWrite struct{ cancel context.CancelFunc }

func (w cancelOnWrite) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestCancelRunningSubsystem(t *testing.T) {
	h := start(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := dial(t, ctx, h.operator)
	in, writer := io.Pipe()
	defer writer.Close()
	defer in.Close()
	// Keep stdin open. Cancel only once the child has signalled readiness.
	code, err := c.Service("echo", in, io.Discard, cancelOnWrite{cancel}, server.HelperTimeout)
	if ctx.Err() != context.Canceled || err == nil || code != 255 {
		t.Fatalf("interrupted stream: status=%d err=%v context=%v", code, err, ctx.Err())
	}
	h.stop()
}
