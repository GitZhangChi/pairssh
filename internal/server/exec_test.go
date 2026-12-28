package server_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/identity"
	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

// Exercise the native SSH messages independently of the PairSSH client.
func TestExecChannelPolicy(t *testing.T) {
	h := start(t)
	peer := h.reader.Peers["host"]
	key, err := identity.ParsePublic(peer.Host)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := h.reader.Signer(false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.DialTimeout("tcp", peer.Address, timeout)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err = raw.SetDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatal(err)
	}
	cc, channels, requests, err := ssh.NewClientConn(raw, peer.Address, &ssh.ClientConfig{
		User: h.reader.Name, ClientVersion: "SSH-2.0-PairSSH_2",
		HostKeyCallback: ssh.FixedHostKey(key), Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := ssh.NewClient(cc, channels, requests)
	defer c.Close()
	if string(c.ServerVersion()) != wire.Version {
		t.Fatal("unexpected SSH profile")
	}

	payload := func(line string) []byte { return ssh.Marshal(wire.Request{Value: line}) }
	for _, bad := range [][]byte{nil, {0, 0, 0, 5, 'x'}, append(payload("pwd"), 0), payload(strings.Repeat("x", wire.MaxCommandBytes+1))} {
		if ch, _, err := c.OpenChannel(wire.ExecChannel, bad); err == nil {
			ch.Close()
			t.Fatal("accepted invalid command framing")
		}
	}

	// Old session/exec clients keep their working directory. A fast command
	// has the same state, yet cannot turn an unapproved job into a subsystem.
	session, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Run("cd 临时 目录"); err != nil {
		t.Fatal(err)
	}
	session.Close()
	for _, tc := range []struct {
		command, output string
		status          uint32
	}{
		{"pwd", "/临时 目录\n", 0}, {"fail", "", 2}, {"exec cmd", "", 2},
	} {
		ch, reqs, err := c.OpenChannel(wire.ExecChannel, payload(tc.command))
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(ch)
		if err != nil || string(data) != tc.output {
			t.Fatalf("%q: %q %v", tc.command, data, err)
		}
		d, err := io.ReadAll(ch.Stderr())
		if err != nil || (len(d) == 0) != (tc.status == 0) {
			t.Fatalf("stderr: %q %v", d, err)
		}
		r, ok := <-reqs
		var exit wire.Exit
		if !ok || r.Type != "exit-status" || ssh.Unmarshal(r.Payload, &exit) != nil || exit.Status != tc.status {
			t.Fatalf("%q: missing or incorrect exit status", tc.command)
		}
		ch.Close()
	}
}

type heldWriter struct{ started, resume chan struct{} }

func (w heldWriter) Write(data []byte) (int, error) {
	close(w.started)
	<-w.resume
	return len(data), nil
}

func TestRejectOverlappingRequests(t *testing.T) {
	h := start(t)
	c := dial(t, t.Context(), h.operator)
	w := heldWriter{make(chan struct{}), make(chan struct{})}
	finished := make(chan error, 1)
	go func() { _, err := c.Run("pwd", w, io.Discard, timeout); finished <- err }()
	select {
	case <-w.started:
	case <-time.After(timeout):
		close(w.resume)
		t.Fatal("first command never produced output")
	}
	_, runErr := c.Run("cd 临时 目录", io.Discard, io.Discard, time.Millisecond)
	_, serviceErr := c.Service("echo", bytes.NewReader(nil), io.Discard, io.Discard, time.Millisecond)
	close(w.resume)
	if !errors.Is(runErr, client.ErrBusy) || !errors.Is(serviceErr, client.ErrBusy) {
		t.Fatalf("unexpected concurrent results: %v %v", runErr, serviceErr)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	run(t, c, "pwd", "/\n", 0)
}
