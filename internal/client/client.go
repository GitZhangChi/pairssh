// Package client implements the SSH transport without a system SSH executable.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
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
	busy   atomic.Bool
	fast   bool

	// Local monotonic boundaries for the optional CLI timing report.
	TCPStart, SSHStart time.Time
}

// Profile owns a validated configuration. Keep it private so a caller cannot
// change a peer's address or pinned key between validation and use.
type Profile struct{ cfg *config.Config }

func Load(dir string) (*Profile, error) {
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, err
	}
	return &Profile{cfg}, nil
}

// Dial validates caller-owned configurations on every call.
func Dial(ctx context.Context, c *config.Config, name string, timeout time.Duration) (*Client, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return (&Profile{c}).Dial(ctx, name, timeout)
}

func (p *Profile) Dial(ctx context.Context, name string, timeout time.Duration) (*Client, error) {
	c := p.cfg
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
	deadline := tcpStart.Add(timeout)
	raw, endpoint, err := dialTCP(ctx, c, peer, deadline)
	if err != nil {
		return nil, err
	}
	sshStart := time.Now()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	_ = raw.SetDeadline(deadline)
	cc, ch, rq, err := ssh.NewClientConn(raw, endpoint, profile)
	if err != nil {
		stop()
		raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return &Client{
		conn: ssh.NewClient(cc, ch, rq), socket: raw, stop: stop,
		fast:     string(cc.ServerVersion()) == wire.Version,
		TCPStart: tcpStart, SSHStart: sshStart,
	}, nil
}

func (c *Client) Close() error { c.stop(); return c.conn.Close() }

// One connection has one working directory and one socket deadline. Reject
// overlap rather than letting an earlier request clear a later one's deadline.
var ErrBusy = errors.New("同一连接正在执行其他请求")

func (c *Client) begin(timeout time.Duration) error {
	if !c.busy.CompareAndSwap(false, true) {
		return ErrBusy
	}
	if err := c.socket.SetDeadline(time.Now().Add(timeout)); err != nil {
		c.busy.Store(false)
		return err
	}
	return nil
}

func (c *Client) end() {
	_ = c.socket.SetDeadline(time.Time{})
	c.busy.Store(false)
}

func (p *Profile) PeerShell(name string) bool {
	return p.cfg.Peers[name].Shell
}

// ValidateShellCommandLength checks the byte length of a remote shell command.
func ValidateShellCommandLength(line string) error {
	if len(line) > wire.MaxShellCommandBytes {
		return fmt.Errorf("命令超过 %d 字节", wire.MaxShellCommandBytes)
	}
	return nil
}

// ValidateCommandLength checks the byte length of the complete SSH exec request text.
func ValidateCommandLength(line string) error {
	if len(line) > wire.MaxCommandBytes {
		return fmt.Errorf("命令超过 %d 字节", wire.MaxCommandBytes)
	}
	return nil
}

func (c *Client) Run(line string, out, diag io.Writer, timeout time.Duration) (int, error) {
	if err := ValidateCommandLength(line); err != nil {
		return 2, err
	}
	if err := c.begin(timeout); err != nil {
		return 255, err
	}
	defer c.end()

	// Select the protocol before sending anything. An unsuccessful open may
	// still have executed the command, so never fall back after this point.
	payload := ssh.Marshal(wire.Request{Value: line})
	kind, extra := "session", []byte(nil)
	if c.fast {
		kind, extra = wire.ExecChannel, payload
	}
	ch, requests, err := c.conn.OpenChannel(kind, extra)
	if err != nil {
		return 255, err
	}
	defer ch.Close()
	if !c.fast {
		if err := request(ch, "exec", payload); err != nil {
			return 255, err
		}
	}
	return c.receive(ch, requests, out, diag)
}

func request(ch ssh.Channel, kind string, payload []byte) error {
	ok, err := ch.SendRequest(kind, true, payload)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("对端拒绝 %s 请求", kind)
	}
	return nil
}

// Service streams raw bytes. EOF half-closes stdin while stdout and stderr
// continue draining. An io.ReadCloser is owned for the duration of the call
// and closed if the remote end stops while a local read is pending.
func (c *Client) Service(name string, in io.Reader, out, diag io.Writer, timeout time.Duration) (int, error) {
	if err := c.begin(timeout); err != nil {
		return 255, err
	}
	defer c.end()
	ch, requests, err := c.conn.OpenChannel("session", nil)
	if err != nil {
		return 255, err
	}
	defer ch.Close()
	if err := request(ch, "subsystem", ssh.Marshal(wire.Request{Value: name})); err != nil {
		return 255, err
	}
	input := make(chan error, 1)
	go func() {
		_, err := io.Copy(ch, in)
		input <- err
		if err != nil {
			_ = ch.Close()
			return
		}
		_ = ch.CloseWrite()
	}()
	code, err := c.receive(ch, requests, out, diag)
	select {
	case inputErr := <-input:
		if err == nil && inputErr != nil && code == 0 {
			return 255, inputErr
		}
	default:
		if closer, ok := in.(io.ReadCloser); ok {
			_ = closer.Close()
		}
	}
	return code, err
}
