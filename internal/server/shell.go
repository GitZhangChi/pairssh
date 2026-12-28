package server

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type ptySession interface {
	io.ReadWriteCloser
	Resize(cols, rows uint32) error
	Wait() int
	Kill()
}

var allowedEnv = map[string]bool{
	"TERM":      true,
	"COLORTERM": true,
	"NO_COLOR":  true,
	"LANG":      true,
	"LC_ALL":    true,
	"LC_CTYPE":  true,
}

func clampDim(v, def, max uint32) uint32 {
	if v == 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

func parsePtyReq(payload []byte) (*wire.PtyReq, bool) {
	if len(payload) > 4096 {
		return nil, false
	}
	var req wire.PtyReq
	if ssh.Unmarshal(payload, &req) != nil {
		return nil, false
	}
	if len(req.Term) > 128 || !wire.SafeLine(req.Term) {
		return nil, false
	}
	if req.Term == "" {
		req.Term = "xterm-256color"
	}
	req.Columns = clampDim(req.Columns, 80, 1000)
	req.Rows = clampDim(req.Rows, 24, 500)
	return &req, true
}

func parseWindowChange(payload []byte) (uint32, uint32, bool) {
	if len(payload) > 64 {
		return 0, 0, false
	}
	var req wire.WindowChange
	if ssh.Unmarshal(payload, &req) != nil {
		return 0, 0, false
	}
	return clampDim(req.Columns, 80, 1000), clampDim(req.Rows, 24, 500), true
}

func parseEnvReq(payload []byte) (string, bool) {
	if len(payload) > 1024 {
		return "", false
	}
	var req wire.EnvReq
	if ssh.Unmarshal(payload, &req) != nil {
		return "", false
	}
	if !allowedEnv[req.Name] || len(req.Value) > 256 || !wire.SafeLine(req.Value) {
		return "", false
	}
	return req.Name + "=" + req.Value, true
}

func mergeEnv(base, overrides []string) []string {
	result := make([]string, 0, len(base)+len(overrides))
	index := make(map[string]int, len(base))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key := envKey(k)
		if idx, exists := index[key]; exists {
			result[idx] = entry
		} else {
			index[key] = len(result)
			result = append(result, entry)
		}
	}
	for _, entry := range overrides {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key := envKey(k)
		if idx, exists := index[key]; exists {
			result[idx] = entry
		} else {
			index[key] = len(result)
			result = append(result, entry)
		}
	}
	return result
}

func runShell(ctx context.Context, ch ssh.Channel, reqs <-chan *ssh.Request, command string, pty *wire.PtyReq, extraEnv []string, cfg *config.ShellConfig) int {
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	env := append([]string{}, extraEnv...)
	if pty != nil && pty.Term != "" {
		env = append(env, "TERM="+pty.Term)
	}

	cmd, err := buildShellCommand(childCtx, cfg, command, pty != nil, env)
	if err != nil {
		go ssh.DiscardRequests(reqs)
		return writeError(ch.Stderr(), err)
	}

	if pty != nil {
		ps, err := startPTY(cmd, pty.Columns, pty.Rows)
		if err == nil {
			return runPTYSession(childCtx, cancel, ch, reqs, ps)
		}
		if !errors.Is(err, errPTYUnsupported) {
			go ssh.DiscardRequests(reqs)
			return writeError(ch.Stderr(), err)
		}
		// Rebuild cleanly if PTY is unavailable on the platform and fall back to pipes.
		cmd, err = buildShellCommand(childCtx, cfg, command, false, env)
		if err != nil {
			go ssh.DiscardRequests(reqs)
			return writeError(ch.Stderr(), err)
		}
	}

	return runPipedCommand(childCtx, cancel, ch, reqs, cmd)
}

func runPTYSession(ctx context.Context, cancel context.CancelFunc, ch ssh.Channel, reqs <-chan *ssh.Request, ps ptySession) int {
	defer ps.Close()
	stop := context.AfterFunc(ctx, func() {
		ps.Kill()
		_ = ps.Close()
	})
	defer stop()

	go func() {
		for req := range reqs {
			if req.Type == "window-change" {
				if cols, rows, ok := parseWindowChange(req.Payload); ok {
					_ = ps.Resize(cols, rows)
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
					continue
				}
			}
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
		cancel()
	}()

	go func() {
		_, _ = io.Copy(ps, ch)
	}()

	_, _ = io.Copy(ch, ps)
	return ps.Wait()
}

func runPipedCommand(ctx context.Context, cancel context.CancelFunc, ch ssh.Channel, reqs <-chan *ssh.Request, cmd *exec.Cmd) int {
	go func() {
		ssh.DiscardRequests(reqs)
		cancel()
	}()
	preparePipedCommand(cmd)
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

	if err := cmd.Start(); err != nil {
		return writeError(ch.Stderr(), errors.New("无法启动远端 Shell"))
	}
	var procMu sync.Mutex
	reaped := false
	stop := context.AfterFunc(ctx, func() {
		procMu.Lock()
		if !reaped {
			killProcessGroup(cmd)
		}
		procMu.Unlock()
		_ = stdout.Close()
		_ = stderr.Close()
	})
	defer stop()

	go func() {
		_, _ = io.Copy(in, ch)
		_ = in.Close()
	}()

	diag := make(chan error, 1)
	go func() { diag <- copyOutput(ch.Stderr(), stderr) }()
	_ = copyOutput(ch, stdout)
	<-diag
	err = cmd.Wait()
	procMu.Lock()
	reaped = true
	procMu.Unlock()
	return exitStatus(err)
}

var errPTYUnsupported = errors.New("当前平台不支持 PTY")

func homeDir() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	return ""
}
