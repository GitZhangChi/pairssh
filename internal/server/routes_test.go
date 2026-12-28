package server_test

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/config"
)

func TestRouteFallbackBeforeSSHOnly(t *testing.T) {
	fixture := start(t)
	host := fixture.reader.Peers["host"]
	reader := fixture.reader
	reader.Address, reader.Share = "", ""
	// Queue any unexpected fallback connection until both refusals finish.
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	other := probe.Addr().String()
	for _, tc := range []struct {
		message, pin, dir string
	}{
		{"host key mismatch", host.Client, reader.Dir},
		{"unable to authenticate", host.Host, fixture.operator.Dir},
	} {
		t.Run(tc.message, func(t *testing.T) {
			c := reader
			c.Dir = tc.dir
			c.Peers = map[string]config.Peer{"host": {
				Address: host.Address, FallbackAddresses: []string{other}, Keys: config.Keys{Host: tc.pin},
			}}
			conn, err := client.Dial(t.Context(), &c, "host", timeout)
			if err == nil {
				conn.Close()
				t.Fatal("unexpected authentication success")
			}
			if !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q, got %v", tc.message, err)
			}
		})
	}
	if err := probe.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if conn, err := probe.Accept(); err == nil {
		conn.Close()
		t.Fatal("client contacted fallback after an SSH rejection")
	} else if !os.IsTimeout(err) {
		t.Fatal(err)
	}

	// The closed endpoint now fails at TCP. The next route should work with
	// the original pin, name and client key.
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	reader.Peers = map[string]config.Peer{"host": {
		Address: other, FallbackAddresses: []string{host.Address}, Keys: config.Keys{Host: host.Host},
	}}
	run(t, dial(t, t.Context(), reader), "echo paired", "paired\n", 0)
}
