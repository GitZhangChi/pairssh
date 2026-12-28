package server_test

import (
	"io"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/client"
)

// Use the same server and command to measure two different costs. A warm
// command must never stand in for the first command on a fresh connection.
func BenchmarkHostname(b *testing.B) {
	fixture := start(b)
	connect := func(b *testing.B) *client.Client {
		c, err := client.Dial(b.Context(), &fixture.reader, "host", timeout)
		if err != nil {
			b.Fatal(err)
		}
		return c
	}
	hostname := func(b *testing.B, c *client.Client) {
		if code, err := c.Run("hostname", io.Discard, io.Discard, timeout); err != nil || code != 0 {
			b.Fatalf("hostname: status=%d error=%v", code, err)
		}
	}
	b.Run("FreshConnection", func(b *testing.B) {
		for b.Loop() {
			conn := connect(b)
			hostname(b, conn)
			_ = conn.Close()
		}
	})
	b.Run("SameConnection", func(b *testing.B) {
		conn := connect(b)
		defer conn.Close()
		for b.Loop() {
			hostname(b, conn)
		}
	})
}
