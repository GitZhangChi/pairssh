package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/GitZhangChi/pairssh/internal/termio"
	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type ShellOptions struct {
	Command string
	PTY     bool
	Term    string
	Cols    uint32
	Rows    uint32
	Env     map[string]string
	Resize  <-chan termio.WindowSize
}

// Shell opens an interactive remote shell or executes a general OS command
// when authorized by the server peer configuration.
func (c *Client) Shell(ctx context.Context, opts ShellOptions, in io.Reader, out, diag io.Writer) (int, error) {
	if opts.Command != "" {
		if err := ValidateShellCommandLength(opts.Command); err != nil {
			return 2, err
		}
		if strings.ContainsRune(opts.Command, 0) {
			return 2, errors.New("命令不能包含空字符")
		}
	}
	if !c.busy.CompareAndSwap(false, true) {
		return 255, ErrBusy
	}
	defer c.end()
	if err := c.socket.SetDeadline(time.Time{}); err != nil {
		return 255, err
	}

	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go c.keepaliveLoop(sessCtx)

	ch, requests, err := c.conn.OpenChannel("session", nil)
	if err != nil {
		return 255, err
	}
	defer ch.Close()

	for name, value := range opts.Env {
		if value == "" {
			continue
		}
		// Optional hints stay ordered before the acknowledged PTY and shell
		// requests, without a round trip for each variable.
		if _, err := ch.SendRequest("env", false, ssh.Marshal(wire.EnvReq{Name: name, Value: value})); err != nil {
			return 255, err
		}
	}

	if opts.PTY {
		term := opts.Term
		if term == "" {
			term = "xterm-256color"
		}
		cols := opts.Cols
		if cols == 0 {
			cols = 80
		}
		rows := opts.Rows
		if rows == 0 {
			rows = 24
		}
		ptyPayload := ssh.Marshal(wire.PtyReq{
			Term:    term,
			Columns: cols,
			Rows:    rows,
			Modes:   "\x00",
		})
		if err := request(ch, "pty-req", ptyPayload); err != nil {
			return 1, fmt.Errorf("对端拒绝 PTY 请求（请确认服务端已为本机开启 shell 权限）")
		}
	}

	if opts.Command == "" {
		if err := request(ch, "shell", nil); err != nil {
			return 1, fmt.Errorf("对端拒绝 shell 请求（请确认服务端已为本机开启 shell 权限）")
		}
	} else {
		if err := request(ch, wire.ShellExecRequest, ssh.Marshal(wire.Request{Value: opts.Command})); err != nil {
			return 1, fmt.Errorf("对端拒绝远端命令执行（请确认服务端已为本机开启 shell 权限）")
		}
	}

	if opts.PTY && opts.Resize != nil {
		go func() {
			for {
				select {
				case <-sessCtx.Done():
					return
				case sz, ok := <-opts.Resize:
					if !ok {
						return
					}
					_, _ = ch.SendRequest("window-change", false, ssh.Marshal(wire.WindowChange{
						Columns: sz.Cols,
						Rows:    sz.Rows,
					}))
				}
			}
		}()
	}

	inputErr := make(chan error, 1)
	go func() {
		var err error
		if in != nil {
			_, err = io.Copy(ch, in)
		}
		if err == nil {
			err = ch.CloseWrite()
		}
		// A command can exit before consuming all of stdin. In that case
		// SSH writes return EOF and the remote exit status still applies.
		if err != nil && err != io.EOF {
			inputErr <- err
			_ = ch.Close()
		}
	}()

	code, err := c.receive(ch, requests, out, diag)
	// Never wait for or close a caller's terminal after the command exits.
	select {
	case failure := <-inputErr:
		return 255, failure
	default:
		return code, err
	}
}

func (c *Client) keepaliveLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			done := make(chan error, 1)
			go func() {
				_, _, err := c.conn.SendRequest(wire.KeepaliveRequest, true, nil)
				done <- err
			}()
			timer := time.NewTimer(45 * time.Second)
			select {
			case err := <-done:
				timer.Stop()
				if err != nil {
					_ = c.Close()
					return
				}
			case <-timer.C:
				_ = c.Close()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			}
		}
	}
}
