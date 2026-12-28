package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/server"
	"github.com/GitZhangChi/pairssh/internal/wire"
)

func TestInitWithoutSystemSSH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PAIRSSH_DIR", t.TempDir())
	var out bytes.Buffer
	invoke := func(args ...string) int { return run(context.Background(), args, &bytes.Buffer{}, &out, io.Discard) }
	if invoke("-init") != 0 {
		t.Fatal("cannot generate keys")
	}
	var keys config.Keys
	if json.Unmarshal(out.Bytes(), &keys) != nil || keys.Client == keys.Host || bytes.Contains(out.Bytes(), []byte("PRIVATE")) {
		t.Fatal("unexpected key export")
	}
	for _, args := range [][]string{
		{"-init", "host"}, {"-stream", "host", "id"}, {"-service", "sessions", "host", "command"},
		{"-timeout", "-1s", "host"}, {"-trace", "host"}, {"-trace", "-service", "sessions", "host"},
		{"-trace", "-time", "host", "pwd"},
	} {
		if invoke(args...) != 2 {
			t.Errorf("accepted %v", args)
		}
	}
	if invoke("-h") != 0 {
		t.Fatal("help failed")
	}
}

func TestBatchStopsAtError(t *testing.T) {
	var seen []string
	call := func(line string) int {
		seen = append(seen, line)
		if line == "cat missing" {
			return 1
		}
		return 0
	}
	input := bytes.NewBufferString("help\n\npwd\r\ncat missing\nhostname\n")
	code := commandLoop(t.Context(), "device", input, io.Discard, call)
	if code != 1 || len(seen) != 2 || seen[0] != "pwd" || seen[1] != "cat missing" {
		t.Fatalf("exit %d %v", code, seen)
	}
}

func TestInterruptDuringInput(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if commandLoop(ctx, "device", r, io.Discard, nil) != 130 {
		t.Fatal("blocked input ignored cancellation")
	}
}

func TestInterruptDuringCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	code := commandLoop(ctx, "host", strings.NewReader("pwd\n"), io.Discard, func(string) int {
		cancel()
		return 255
	})
	if code != 130 {
		t.Fatalf("interrupted command: exit %d", code)
	}
}

// Run the actual flag, transport and output paths with two disposable identities.
func localPeer(t *testing.T) (net.Listener, *config.Config) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	host := &config.Config{Name: "host", Dir: t.TempDir(), Share: t.TempDir(), Address: l.Addr().String()}
	reader := config.Config{Name: "reader", Dir: t.TempDir(), Share: t.TempDir(), Address: "127.0.0.1:24823"}
	keys, err := config.Init(reader.Dir)
	if err != nil {
		t.Fatal(err)
	}
	host.Peers = map[string]config.Peer{"reader": {Address: reader.Address, Keys: keys}}
	keys, err = config.Init(host.Dir)
	if err != nil {
		t.Fatal(err)
	}
	reader.Peers = map[string]config.Peer{"host": {Address: host.Address, Keys: keys}}
	raw, err := json.Marshal(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reader.Dir, "config.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAIRSSH_DIR", reader.Dir)
	return l, host
}

func TestHandshakeFailure(t *testing.T) {
	t.Run("interrupt", func(t *testing.T) { stalledHandshake(t, true, 130) })
	t.Run("timeout", func(t *testing.T) { stalledHandshake(t, false, 255) })
}

func stalledHandshake(t *testing.T, interrupt bool, want int) {
	l, _ := localPeer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan struct{})
	go func() {
		if conn, err := l.Accept(); err == nil {
			defer conn.Close()
			var first [1]byte
			if _, err := conn.Read(first[:]); err == nil {
				close(ready)
				if interrupt {
					cancel()
				}
			}
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	var diag bytes.Buffer
	args := []string{"host", "pwd"}
	if !interrupt {
		args = append([]string{"-timeout", "500ms"}, args...)
	}
	code := run(ctx, args, nil, io.Discard, &diag)
	select {
	case <-ready:
	default:
		t.Fatal("SSH handshake did not start")
	}
	if code != want || (diag.Len() == 0) != interrupt {
		t.Fatalf("exit %d, stderr %q", code, diag.String())
	}
}

func TestOversizedCommandBeforeDial(t *testing.T) {
	l, _ := localPeer(t)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// The space separating the last two arguments brings the total to 4097 bytes.
	text := strings.Repeat("x", wire.MaxCommandBytes-len("echo 中"))
	for _, args := range [][]string{
		{"host", "echo", text, "中"},
		{"-trace", "host", "echo", text, "中"},
		{"-dir", t.TempDir(), "host", "echo", text, "中"},
	} {
		var out, diag bytes.Buffer
		code := run(t.Context(), args, nil, &out, &diag)
		if code != 2 || out.Len() != 0 || diag.String() != "命令超过 4096 字节\n" {
			t.Errorf("%s: exit %d, stdout %d bytes, stderr %d bytes", args[0], code, out.Len(), diag.Len())
		}
	}
}

func TestTraceAndCommandLimit(t *testing.T) {
	l, host := localPeer(t)
	s, err := server.New(host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var out, diag bytes.Buffer
	text := strings.Repeat("x", wire.MaxCommandBytes-len("echo 中")) + "中"
	code := run(ctx, []string{"-trace", "host", "echo", text}, nil, &out, &diag)
	var fields map[string]int64
	if code != 0 || out.String() != text+"\n" || json.Unmarshal(diag.Bytes(), &fields) != nil {
		t.Fatalf("exit %d, stdout %d bytes, stderr %q", code, out.Len(), diag.String())
	}
	for _, key := range []string{"config_us", "keys_setup_us", "tcp_us", "ssh_auth_us", "command_us", "first_stdout_us", "stdout_us", "status_tail_us", "close_us", "total_us"} {
		if v, ok := fields[key]; !ok || v < 0 || v > fields["total_us"] {
			t.Errorf("invalid timing %s: %v", key, fields)
		}
	}
	// Each of the three parts is truncated to whole microseconds.
	diff := fields["command_us"] - fields["first_stdout_us"] - fields["stdout_us"] - fields["status_tail_us"]
	if diff < 0 || diff > 2 {
		t.Fatalf("inconsistent command timing: %v", fields)
	}
	out.Reset()
	diag.Reset()
	code = run(ctx, []string{"-trace", "host", "echo", text + "!"}, nil, &out, &diag)
	if code != 2 || out.Len() != 0 || diag.String() != "命令超过 4096 字节\n" {
		t.Fatalf("oversized traced command: exit %d, stdout %d bytes, stderr %d bytes", code, out.Len(), diag.Len())
	}
	out.Reset()
	diag.Reset()
	input := strings.NewReader("echo ok\necho " + text + "!\necho skipped\n")
	code = run(ctx, []string{"host"}, input, &out, &diag)
	if code != 2 || out.String() != "ok\n" || diag.String() != "命令超过 4096 字节\n" {
		t.Fatalf("oversized batch command: exit %d, stdout %d bytes, stderr %d bytes", code, out.Len(), diag.Len())
	}
}

func TestOfflineCommands(t *testing.T) {
	t.Setenv("PAIRSSH_DIR", t.TempDir())
	var out, diag bytes.Buffer
	invoke := func(want int, args ...string) string {
		t.Helper()
		out.Reset()
		diag.Reset()
		if got := run(t.Context(), args, nil, &out, &diag); got != want {
			t.Fatalf("%v returned %d, expected %d: %s", args, got, want, diag.String())
		}
		return out.String()
	}
	if !strings.HasPrefix(invoke(0, "-version"), "pairssh ") {
		t.Fatal("missing version")
	}
	for _, args := range [][]string{
		{"-key", "client"}, {"-init", "-key", "private"}, {"-init", "-check"},
		{"-version", "-init"}, {"-check", "host"}, {"-trace", "-check"},
	} {
		invoke(2, args...)
	}
	var keys config.Keys
	if err := json.Unmarshal([]byte(invoke(0, "-init")), &keys); err != nil {
		t.Fatal(err)
	}
	if invoke(0, "-init", "-key", "host") != keys.Host+"\n" || invoke(0, "-init", "-key", "client") != keys.Client+"\n" {
		t.Fatal("incorrect public key selection")
	}
	invoke(2, "-check")
	l, _ := localPeer(t)
	l.Close() // No reachable server is required for an offline check.
	invoke(0, "-check")
	if err := os.Remove(filepath.Join(config.Directory(), "client.pem")); err != nil {
		t.Fatal(err)
	}
	invoke(2, "-check")
}

func TestJSONLCLI(t *testing.T) {
	for _, args := range [][]string{
		{"-jsonl"}, {"-jsonl", "host", "pwd"}, {"-jsonl", "-service", "export", "host"},
		{"-jsonl", "-time", "host"}, {"-jsonl", "-trace", "host"}, {"-jsonl", "-check"},
	} {
		if got := run(t.Context(), args, nil, io.Discard, io.Discard); got != 2 {
			t.Fatalf("%v: exit %d", args, got)
		}
	}
	l, host := localPeer(t)
	if err := os.Mkdir(filepath.Join(host.Share, "daily"), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := server.New(host)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	in := strings.NewReader(`{"command":"cd daily"}
{"command":"cat missing"}
{"command":"pwd"}
{"command":"echo 中文"}
`)
	var out, diag bytes.Buffer
	code := run(ctx, []string{"-jsonl", "host"}, in, &out, &diag)
	if code != 0 || diag.Len() > 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	dec := json.NewDecoder(&out)
	for i, want := range []jsonReply{{}, {Status: 1}, {Stdout: "/daily\n"}, {Stdout: "中文\n"}} {
		var got jsonReply
		if err := dec.Decode(&got); err != nil || got.Status != want.Status || got.Stdout != want.Stdout || (got.Stderr == "") != (want.Status == 0) {
			t.Fatalf("response %d: %+v, %v", i, got, err)
		}
	}
	if dec.Decode(new(jsonReply)) != io.EOF {
		t.Fatal("unexpected extra response")
	}
}
