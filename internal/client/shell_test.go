package client

import (
	"errors"
	"io"
	"net"
	"slices"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type shellPeer struct {
	ssh.Conn
	ch *shellChannel
}

func (p shellPeer) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	return p.ch, nil, nil
}

type shellChannel struct {
	ssh.Channel
	envErr error
	kinds  []string
	acks   []bool
}

func (ch *shellChannel) Close() error { return nil }

func (ch *shellChannel) SendRequest(kind string, wantReply bool, _ []byte) (bool, error) {
	ch.kinds = append(ch.kinds, kind)
	ch.acks = append(ch.acks, wantReply)
	if kind == "env" {
		return false, ch.envErr
	}
	// Accept the PTY and refuse the final request.
	return kind == "pty-req", nil
}

func TestShellOnlySkipsEnvReplies(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		envErr        error
		kinds         []string
		acks          []bool
	}{
		{"interactive", "", nil, []string{"env", "env", "pty-req", "shell"}, []bool{false, false, true, true}},
		{"command", "echo test", nil, []string{"env", "env", "pty-req", wire.ShellExecRequest}, []bool{false, false, true, true}},
		{"write_error", "echo test", io.ErrClosedPipe, []string{"env"}, []bool{false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock, remote := net.Pipe()
			defer sock.Close()
			defer remote.Close()
			ch := &shellChannel{envErr: tc.envErr}
			c := Client{socket: sock, conn: &ssh.Client{Conn: shellPeer{ch: ch}}}
			opts := ShellOptions{PTY: true, Command: tc.command, Env: map[string]string{"TERM": "xterm", "LANG": "C", "LC_ALL": ""}}
			code, err := c.Shell(t.Context(), opts, nil, io.Discard, io.Discard)
			if code == 0 || err == nil || !slices.Equal(ch.kinds, tc.kinds) || !slices.Equal(ch.acks, tc.acks) {
				t.Fatalf("exit=%d err=%v requests=%v wantReply=%v", code, err, ch.kinds, ch.acks)
			}
			if tc.envErr != nil && (code != 255 || !errors.Is(err, tc.envErr)) {
				t.Fatalf("write failure: exit=%d err=%v", code, err)
			}
		})
	}
}
