package client

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

// Test the framing independently of the server, including an ambiguous close.
type replyChannel struct {
	ssh.Channel
	stdout, stderr bytes.Buffer
}

func (c *replyChannel) Read(b []byte) (int, error) { return c.stdout.Read(b) }
func (c *replyChannel) Stderr() io.ReadWriter      { return &c.stderr }

func TestRequireOneExitStatus(t *testing.T) {
	ok := ssh.Marshal(wire.Exit{Status: 0})
	for _, records := range [][][]byte{
		nil, {nil}, {ok, ok}, {nil, ok}, {ok, nil}, {ssh.Marshal(wire.Exit{Status: 256})},
	} {
		requests := make(chan *ssh.Request, len(records))
		for _, payload := range records {
			requests <- &ssh.Request{Type: "exit-status", Payload: payload}
		}
		close(requests)
		code, err := new(Client).receive(&replyChannel{}, requests, io.Discard, io.Discard)
		if code != 255 || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("records %v: exit %d, error %v", records, code, err)
		}
	}
}

type brokenOutput struct{}

func (brokenOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

type notifyClose struct {
	ssh.Conn
	closed chan struct{}
}

func (f notifyClose) Close() error { close(f.closed); return nil }

func TestFailedOutputWaitsForDiagnostics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closed := make(chan struct{})
		c := &Client{conn: &ssh.Client{Conn: notifyClose{closed: closed}}, stop: func() bool { return false }}
		ch := new(replyChannel)
		ch.stdout.WriteString("message")
		ch.stderr.WriteString("problem")
		requests := make(chan *ssh.Request)
		close(requests)
		r, w := io.Pipe()
		defer r.Close()
		defer w.Close()
		done := make(chan error, 1)
		go func() {
			_, err := c.receive(ch, requests, brokenOutput{}, w)
			done <- err
		}()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Fatal("transport stayed open on output failure")
		}
		select {
		case <-done:
			t.Fatal("returned while stderr was still in use")
		default:
		}
		got := make([]byte, len("problem"))
		if _, err := io.ReadFull(r, got); err != nil || string(got) != "problem" {
			t.Fatal("missing stderr")
		}
		select {
		case err := <-done:
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("did not release output buffers")
		}
	})
}
