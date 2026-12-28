package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/server"
)

func TestShellFlagValidation(t *testing.T) {
	t.Setenv("PAIRSSH_DIR", t.TempDir())
	for _, args := range [][]string{
		{"-sh", "-builtin", "host"},
		{"-t", "-T", "host"},
		{"-builtin", "-t", "host"},
		{"-builtin", "-T", "host"},
		{"-sh", "-jsonl", "host"},
		{"-sh", "-trace", "host", "pwd"},
		{"-sh", "-service", "export", "host"},
		{"-sh", "-check"},
	} {
		if code := run(t.Context(), args, nil, io.Discard, io.Discard); code != 2 {
			t.Errorf("expected exit 2 for %v, got %d", args, code)
		}
	}
}

func TestShellCLIDefaultAndBuiltinOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell cli test")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })

	hostDir, cliDir := t.TempDir(), t.TempDir()
	hostKeys, err := config.Init(hostDir)
	if err != nil {
		t.Fatal(err)
	}
	cliKeys, err := config.Init(cliDir)
	if err != nil {
		t.Fatal(err)
	}
	hostCfg := &config.Config{
		Name:   "srv",
		Dir:    hostDir,
		Listen: l.Addr().String(),
		Share:  t.TempDir(),
		Peers: map[string]config.Peer{
			"desk": {
				Sources: []string{"127.0.0.1"},
				Keys:    config.Keys{Client: cliKeys.Client},
				Shell:   true,
			},
		},
	}
	srv, err := server.New(hostCfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	cliCfg := config.Config{
		Name: "desk",
		Peers: map[string]config.Peer{
			"srv": {
				Address: l.Addr().String(),
				Keys:    config.Keys{Host: hostKeys.Host},
				Shell:   true,
			},
		},
	}
	raw, err := json.Marshal(cliCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "config.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAIRSSH_DIR", cliDir)

	var out, diag bytes.Buffer
	code := run(ctx, []string{"srv", "printf", "'cli-shell-ok'"}, nil, &out, &diag)
	if code != 0 || out.String() != "cli-shell-ok" {
		t.Fatalf("default shell cli failed: code=%d out=%q diag=%q", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	code = run(ctx, []string{"-builtin", "srv", "pwd"}, nil, &out, &diag)
	if code != 0 || strings.TrimSpace(out.String()) != "/" {
		t.Fatalf("-builtin override failed: code=%d out=%q diag=%q", code, out.String(), diag.String())
	}
}
