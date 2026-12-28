package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/GitZhangChi/pairssh/internal/config"
)

// dialTCP stops at the first connected socket. Host verification and SSH
// authentication happen exactly once, outside the route selection loop.
func dialTCP(ctx context.Context, c *config.Config, peer config.Peer, deadline time.Time) (net.Conn, string, error) {
	d := net.Dialer{Deadline: deadline}
	if c.Address != "" {
		local := netip.MustParseAddrPort(c.Address).Addr()
		d.LocalAddr = &net.TCPAddr{IP: local.AsSlice()}
		conn, err := d.DialContext(ctx, "tcp4", peer.Address)
		if op, ok := errors.AsType[*os.SyscallError](err); ok && op.Syscall == "bind" {
			err = fmt.Errorf("旧版 address 绑定失败，请检查本机网络或迁移至 listen 和 sources 配置（%w）", err)
		}
		return conn, peer.Address, err
	}
	if len(peer.FallbackAddresses) == 0 {
		conn, err := d.DialContext(ctx, "tcp", peer.Address)
		return conn, peer.Address, err
	}
	addresses := append([]string{peer.Address}, peer.FallbackAddresses...)
	return dialOrdered(ctx, addresses, deadline, d.DialContext)
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

func dialOrdered(ctx context.Context, addresses []string, deadline time.Time, dial dialFunc) (net.Conn, string, error) {
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	var failures []error
	for i, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		now := time.Now()
		if !now.Before(deadline) {
			return nil, "", context.DeadlineExceeded
		}
		// A stalled route gets an equal share. Fast failures donate their
		// unused time to the remaining routes and the single SSH handshake.
		until := now.Add(deadline.Sub(now) / time.Duration(len(addresses)-i))
		attempt, cancel := context.WithDeadline(ctx, until)
		conn, err := dial(attempt, "tcp", address)
		cancel()
		if err == nil {
			return conn, address, nil
		}
		failures = append(failures, err)
	}
	return nil, "", errors.Join(failures...)
}
