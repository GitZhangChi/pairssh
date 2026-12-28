package client

import (
	"errors"
	"io"
	"sync"

	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

// Most commands return just one short line. Reuse the scratch space for
// file reads and subsystem streams instead of allocating 32 KiB per pump.
var copyBuffers = sync.Pool{New: func() any { return new([32 << 10]byte) }}

func (c *Client) drain(dst io.Writer, src io.Reader) error {
	buf := copyBuffers.Get().(*[32 << 10]byte)
	defer copyBuffers.Put(buf)
	_, err := io.CopyBuffer(dst, src, buf[:])
	if err != nil {
		// Channel.Close only sends a close packet. Closing the transport
		// wakes the other stream even when the peer won't acknowledge it.
		_ = c.Close()
	}
	return err
}

func (c *Client) receive(ch ssh.Channel, requests <-chan *ssh.Request, out, diag io.Writer) (int, error) {
	status := make(chan int, 1)
	go func() {
		code := -1
		for r := range requests {
			if r.Type == "exit-status" {
				var exit wire.Exit
				if code == -1 && ssh.Unmarshal(r.Payload, &exit) == nil && exit.Status <= 255 {
					code = int(exit.Status)
				} else {
					code = -2
				}
			}
			if r.WantReply {
				_ = r.Reply(false, nil)
			}
		}
		status <- code
	}()
	diagnostics := make(chan error, 1)
	go func() { diagnostics <- c.drain(diag, ch.Stderr()) }()
	// Always join both pumps before exposing their buffers to the caller.
	outErr := c.drain(out, ch)
	diagErr, code := <-diagnostics, <-status
	if err := errors.Join(outErr, diagErr); err != nil {
		return 255, err
	}
	if code < 0 {
		return 255, io.ErrUnexpectedEOF
	}
	return code, nil
}
