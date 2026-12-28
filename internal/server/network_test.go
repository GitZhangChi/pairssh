package server_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/server"
)

// Exercise both filters. A connection from an allowed IP must not borrow
// another device's prefix during public-key authentication.
func TestOneWayPairing(t *testing.T) {
	for _, tc := range []struct{ network, bind, destination, source, other string }{
		{"tcp4", "127.0.0.1", "localhost", "127.0.0.0/8", "192.0.2.1"},
		{"tcp6", "::1", "::1", "::1/128", "2001:db8::1"},
	} {
		t.Run(tc.network, func(t *testing.T) {
			l, err := net.Listen(tc.network, net.JoinHostPort(tc.bind, "0"))
			if err != nil {
				if tc.network == "tcp6" {
					t.Skipf("IPv6 loopback unavailable: %v", err)
				}
				t.Fatal(err)
			}
			defer l.Close()
			_, port, err := net.SplitHostPort(l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			host, h := device(t, "host", "")
			reader, r := device(t, "reader", "")
			denied, d := device(t, "other", "")
			host.Listen = l.Addr().String()
			host.Peers = map[string]config.Peer{
				reader.Name: {Keys: config.Keys{Client: r.Client}, Sources: []string{tc.source}},
				denied.Name: {Keys: config.Keys{Client: d.Client}, Sources: []string{tc.other}},
			}
			reader.Share, denied.Share = "", ""
			reader.Peers = map[string]config.Peer{
				host.Name: {Address: net.JoinHostPort(tc.destination, port), Keys: config.Keys{Host: h.Host}},
			}
			denied.Peers = reader.Peers
			// Neither role depends on an unused private key.
			for _, key := range []string{filepath.Join(host.Dir, "client.pem"), filepath.Join(reader.Dir, "host.pem")} {
				if err := os.Remove(key); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := server.New(&reader); err == nil {
				t.Fatal("outbound-only configuration started a server")
			}
			s, err := server.New(&host)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- s.Serve(ctx, l) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			if err := denied.Validate(); err != nil {
				t.Fatal(err)
			}
			if c, err := client.Dial(ctx, &denied, host.Name, timeout); err == nil {
				c.Close()
				t.Fatal("authenticated a valid key from another device's network")
			}
			run(t, dial(t, ctx, reader), "echo paired", "paired\n", 0)
		})
	}
}
