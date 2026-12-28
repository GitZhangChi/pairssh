// Package client implements the SSH transport without a system SSH executable.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/identity"
	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type Client struct {
	conn   *ssh.Client
	socket net.Conn
	stop   func() bool

	// Local monotonic boundaries for the optional CLI timing report.
	TCPStart, SSHStart time.Time
}

func Dial(ctx context.Context, c *config.Config, name string, timeout time.Duration) (*Client, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	peer, ok := c.Peers[name]
	if !ok {
		return nil, fmt.Errorf("设备 %q 未配对", name)
	}
	if peer.Address == "" {
		return nil, fmt.Errorf("设备 %q 仅获准入站，请设置 address 和 host_key 才能连接", name)
	}
	host, err := identity.ParsePublic(peer.Host)
	if err != nil {
		return nil, err
	}
	signer, err := c.Signer(false)
	if err != nil {
		return nil, err
	}
	profile := &ssh.ClientConfig{
		Config: wire.Algorithms(), User: c.Name, ClientVersion: wire.Version,
		HostKeyCallback: ssh.FixedHostKey(host), HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
	}
	tcpStart := time.Now()
	// DNS, TCP and SSH share one connection budget. Only legacy peers
	// require a fixed source address. Let the OS pick the route otherwise.
	d := net.Dialer{Deadline: tcpStart.Add(timeout)}
	network := "tcp"
	if c.Address != "" {
		local := netip.MustParseAddrPort(c.Address).Addr()
		d.LocalAddr = &net.TCPAddr{IP: local.AsSlice()}
		network = "tcp4"
	}
	raw, err := d.DialContext(ctx, network, peer.Address)
	if err != nil {
		return nil, err
	}
	sshStart := time.Now()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	_ = raw.SetDeadline(d.Deadline)
	cc, ch, rq, err := ssh.NewClientConn(raw, peer.Address, profile)
	if err != nil {
		stop()
		raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return &Client{
		conn: ssh.NewClient(cc, ch, rq), socket: raw, stop: stop,
		TCPStart: tcpStart, SSHStart: sshStart,
	}, nil
}

func (c *Client) Close() error { c.stop(); return c.conn.Close() }

// ValidateCommandLength checks the byte length of the complete SSH exec request text.
func ValidateCommandLength(line string) error {
	if len(line) > wire.MaxCommandBytes {
		return fmt.Errorf("命令超过 %d 字节", wire.MaxCommandBytes)
	}
	return nil
}

func (c *Client) Run(line string, out, diag io.Writer, timeout time.Duration) (int, error) {
	// Reject before Session.Run can include the whole command in an error.
	if err := ValidateCommandLength(line); err != nil {
		return 2, err
	}
	_ = c.socket.SetDeadline(time.Now().Add(timeout))
	defer c.socket.SetDeadline(time.Time{})
	sess, err := c.conn.NewSession()
	if err != nil {
		return 255, err
	}
	defer sess.Close()
	sess.Stdout, sess.Stderr = out, diag
	err = sess.Run(line)
	if err == nil {
		return 0, nil
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) && exit.ExitStatus() >= 0 {
		return exit.ExitStatus(), nil
	}
	return 255, err
}

// Service carries the application's own framing without consuming or decoding
// its bytes. Half-close stdin on EOF, but continue draining both output streams.
func (c *Client) Service(name string, in io.Reader, out, diag io.Writer, timeout time.Duration) (int, error) {
	_ = c.socket.SetDeadline(time.Now().Add(timeout))
	defer c.socket.SetDeadline(time.Time{})
	ch, requests, err := c.conn.OpenChannel("session", nil)
	if err != nil {
		return 255, err
	}
	defer ch.Close()
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(wire.Request{Value: name}))
	if err != nil {
		return 255, err
	}
	if !ok {
		return 255, errors.New("对端不允许该子系统")
	}
	status := make(chan int, 1)
	go func() {
		code := -1
		for r := range requests {
			var exit wire.Exit
			if r.Type == "exit-status" && ssh.Unmarshal(r.Payload, &exit) == nil && exit.Status <= 255 {
				code = int(exit.Status)
			}
			if r.WantReply {
				_ = r.Reply(false, nil)
			}
		}
		status <- code
	}()
	go func() {
		if _, err := io.Copy(ch, in); err != nil {
			_ = ch.Close()
			return
		}
		_ = ch.CloseWrite()
	}()
	diagnostics := make(chan error, 1)
	go func() {
		_, err := io.Copy(diag, ch.Stderr())
		if err != nil {
			_ = ch.Close()
		}
		diagnostics <- err
	}()
	if _, err = io.Copy(out, ch); err != nil {
		return 255, err
	}
	if err = <-diagnostics; err != nil {
		return 255, err
	}
	code := <-status
	if code < 0 {
		return 255, io.ErrUnexpectedEOF
	}
	return code, nil
}
