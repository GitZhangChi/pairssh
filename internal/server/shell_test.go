package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/termio"
	"github.com/GitZhangChi/pairssh/internal/wire"
)

func startShellTestServer(t *testing.T, allowShell bool) (*client.Client, func()) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hostDir, clientDir := t.TempDir(), t.TempDir()
	hostKeys, err := config.Init(hostDir)
	if err != nil {
		t.Fatal(err)
	}
	clientKeys, err := config.Init(clientDir)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := &config.Config{
		Name:   "srv",
		Dir:    hostDir,
		Listen: l.Addr().String(),
		Share:  t.TempDir(),
		Peers: map[string]config.Peer{
			"desk": {
				Sources: []string{"127.0.0.1"},
				Keys:    config.Keys{Client: clientKeys.Client},
				Shell:   allowShell,
			},
		},
	}
	srv, err := New(srvCfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()

	cliCfg := &config.Config{
		Name: "desk",
		Dir:  clientDir,
		Peers: map[string]config.Peer{
			"srv": {
				Address: l.Addr().String(),
				Keys:    config.Keys{Host: hostKeys.Host},
				Shell:   allowShell,
			},
		},
	}
	conn, err := client.Dial(ctx, cliCfg, "srv", 10*time.Second)
	if err != nil {
		cancel()
		<-done
		t.Fatal(err)
	}
	cleanup := func() {
		_ = conn.Close()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	return conn, cleanup
}

func TestShellDeniedByDefault(t *testing.T) {
	conn, cleanup := startShellTestServer(t, false)
	defer cleanup()

	var out, diag bytes.Buffer
	code, err := conn.Shell(t.Context(), client.ShellOptions{Command: "echo nope"}, nil, &out, &diag)
	if err == nil || code == 0 {
		t.Fatalf("unauthorized shell exec succeeded: code=%d out=%q", code, out.String())
	}
	code, err = conn.Shell(t.Context(), client.ShellOptions{PTY: true}, strings.NewReader("exit\n"), &out, &diag)
	if err == nil || code == 0 {
		t.Fatalf("unauthorized pty shell succeeded: code=%d out=%q", code, out.String())
	}

	// Built-in commands continue working on the same restricted connection.
	out.Reset()
	diag.Reset()
	code, err = conn.Run("echo restricted", &out, &diag, 5*time.Second)
	if err != nil || code != 0 || out.String() != "restricted\n" {
		t.Fatalf("builtin failed on restricted peer: code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestShellExecPipesAndExitCode(t *testing.T) {
	conn, cleanup := startShellTestServer(t, true)
	defer cleanup()

	t.Run("stdout_stderr_exit", func(t *testing.T) {
		var out, diag bytes.Buffer
		cmd := "printf 'hello-out\\n'; printf 'hello-err\\n' >&2; exit 42"
		if runtime.GOOS == "windows" {
			cmd = "echo hello-out& echo hello-err 1>&2& exit /b 42"
		}
		code, err := conn.Shell(t.Context(), client.ShellOptions{Command: cmd}, nil, &out, &diag)
		if err != nil || code != 42 {
			t.Fatalf("code=%d err=%v out=%q diag=%q", code, err, out.String(), diag.String())
		}
		if !strings.Contains(out.String(), "hello-out") || !strings.Contains(diag.String(), "hello-err") {
			t.Fatalf("unexpected streams out=%q diag=%q", out.String(), diag.String())
		}
	})

	t.Run("stdin_binary_pipe", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix cat binary stream test")
		}
		payload := []byte{0x00, 0x01, 0x02, 0xff, 'A', 'B', '\n'}
		var out, diag bytes.Buffer
		code, err := conn.Shell(t.Context(), client.ShellOptions{Command: "cat"}, bytes.NewReader(payload), &out, &diag)
		if err != nil || code != 0 || !bytes.Equal(out.Bytes(), payload) {
			t.Fatalf("code=%d err=%v got=%x want=%x diag=%q", code, err, out.Bytes(), payload, diag.String())
		}
	})

	t.Run("env_allowlist", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix env check")
		}
		var out, diag bytes.Buffer
		code, err := conn.Shell(t.Context(), client.ShellOptions{
			Command: `printf '%s|%s' "$COLORTERM" "$LD_PRELOAD"`,
			Env: map[string]string{
				"COLORTERM":  "truecolor",
				"LD_PRELOAD": "/tmp/evil.so",
			},
		}, nil, &out, &diag)
		if err != nil || code != 0 || out.String() != "truecolor|" {
			t.Fatalf("code=%d err=%v out=%q diag=%q", code, err, out.String(), diag.String())
		}
	})

	t.Run("large_shell_command", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix large command check")
		}
		// Exceeds built-in 4096-byte cap, fits within 64 KiB shell limit.
		arg := strings.Repeat("a", wire.MaxCommandBytes+500)
		var out, diag bytes.Buffer
		code, err := conn.Shell(t.Context(), client.ShellOptions{Command: "printf %s " + arg}, nil, &out, &diag)
		if err != nil || code != 0 || out.String() != arg {
			t.Fatalf("code=%d err=%v len=%d diag=%q", code, err, out.Len(), diag.String())
		}
	})

	t.Run("builtin_still_sandboxed", func(t *testing.T) {
		var out, diag bytes.Buffer
		code, err := conn.Run("pwd", &out, &diag, 5*time.Second)
		if err != nil || code != 0 || out.String() != "/\n" {
			t.Fatalf("builtin pwd failed on shell peer: code=%d err=%v out=%q", code, err, out.String())
		}
	})
}

func TestShellStdinTermination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix cat stream test")
	}
	for _, tc := range []struct {
		name string
		in   io.Reader
		want error
	}{
		{"nil", nil, nil},
		{"read_error", iotest.ErrReader(io.ErrClosedPipe), io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, cleanup := startShellTestServer(t, true)
			defer cleanup()
			limit := time.AfterFunc(5*time.Second, func() { _ = conn.Close() })
			defer limit.Stop()
			var out bytes.Buffer
			code, err := conn.Shell(t.Context(), client.ShellOptions{Command: "cat && printf done"}, tc.in, &out, io.Discard)
			if tc.want != nil {
				if code != 255 || !errors.Is(err, tc.want) {
					t.Fatalf("exit=%d error=%v, want input error %v", code, err, tc.want)
				}
			} else if code != 0 || err != nil || out.String() != "done" {
				t.Fatalf("exit=%d error=%v out=%q", code, err, out.String())
			}
		})
	}
}

func TestShellPTYAndResize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive PTY verified natively on unix and separately on windows")
	}
	conn, cleanup := startShellTestServer(t, true)
	defer cleanup()

	resize := make(chan termio.WindowSize, 2)
	resize <- termio.WindowSize{Cols: 120, Rows: 40}
	close(resize)

	var out, diag bytes.Buffer
	code, err := conn.Shell(t.Context(), client.ShellOptions{
		Command: "test -t 0 && printf 'TTY_OK_%s\\n' \"$TERM\"",
		PTY:     true,
		Term:    "xterm-256color",
		Cols:    100,
		Rows:    30,
		Resize:  resize,
	}, nil, &out, &diag)
	if err != nil || code != 0 || !strings.Contains(out.String(), "TTY_OK_xterm-256color") {
		t.Fatalf("pty exec failed: code=%d err=%v out=%q diag=%q", code, err, out.String(), diag.String())
	}

	// Interactive shell session over PTY.
	out.Reset()
	diag.Reset()
	inR, inW := bytes.NewBufferString("printf 'INTERACTIVE_OK\\n'\nexit 0\n"), (*bytes.Buffer)(nil)
	_ = inW
	code, err = conn.Shell(t.Context(), client.ShellOptions{
		PTY:  true,
		Term: "xterm-256color",
		Cols: 80,
		Rows: 24,
	}, inR, &out, &diag)
	if err != nil || code != 0 || !strings.Contains(out.String(), "INTERACTIVE_OK") {
		t.Fatalf("interactive pty shell failed: code=%d err=%v out=%q diag=%q", code, err, out.String(), diag.String())
	}
}
