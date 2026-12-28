package client

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type rejectingPeer struct {
	ssh.Conn
	opens int
	kind  string
	data  []byte
}

func (p *rejectingPeer) OpenChannel(kind string, data []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	p.opens++
	p.kind, p.data = kind, data
	return nil, nil, &ssh.OpenChannelError{Reason: ssh.Prohibited}
}

func TestRejectedOpenNeverReplays(t *testing.T) {
	for _, fast := range []bool{true, false} {
		sock, remote := net.Pipe()
		p := new(rejectingPeer)
		c := Client{socket: sock, conn: &ssh.Client{Conn: p}, fast: fast}
		const line = "cd notes"
		status, err := c.Run(line, io.Discard, io.Discard, time.Second)
		sock.Close()
		remote.Close()
		if status != 255 || err == nil || p.opens != 1 {
			t.Fatalf("fast=%t: exit=%d err=%v, sent %d opens", fast, status, err, p.opens)
		}
		if fast {
			if p.kind != wire.ExecChannel || !bytes.Equal(p.data, ssh.Marshal(wire.Request{Value: line})) {
				t.Fatal("fast open did not carry exactly one command")
			}
		} else if p.kind != "session" || len(p.data) != 0 {
			t.Fatal("legacy open carried a command")
		}
	}
}

func TestOversizedCommandDoesNotOpenChannel(t *testing.T) {
	c := new(Client)
	if code, err := c.Run(string(make([]byte, wire.MaxCommandBytes+1)), io.Discard, io.Discard, time.Second); code != 2 || err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("unexpected status %d, err %v", code, err)
	}
}
