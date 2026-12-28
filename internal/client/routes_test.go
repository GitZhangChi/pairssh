package client

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestDialOrderedSharesBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The parent deadline is tighter than the configured TCP/SSH timeout.
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		routes := []string{"primary:22", "backup:22", "last:22", "unused:22"}
		attempts := 0
		dial := func(attempt context.Context, network, endpoint string) (net.Conn, error) {
			if attempts > 2 || network != "tcp" || endpoint != routes[attempts] {
				t.Fatalf("attempt %d: %s %s", attempts, network, endpoint)
			}
			deadline, ok := attempt.Deadline()
			want := []time.Duration{3, 4, 8}[attempts] * time.Second
			if !ok || deadline.Sub(start) != want {
				t.Fatalf("attempt %d deadline = %v, want %v", attempts, deadline.Sub(start), want)
			}
			attempts++
			switch attempts {
			case 1:
				return nil, &net.DNSError{IsNotFound: true}
			case 2:
				<-attempt.Done()
				return nil, attempt.Err()
			default:
				return left, nil
			}
		}
		conn, address, err := dialOrdered(ctx, routes, start.Add(time.Minute), dial)
		if err != nil || conn != left || address != routes[2] || attempts != 3 || time.Since(start) != 4*time.Second {
			t.Fatalf("stored route = %q, attempts = %d, elapsed = %v, error = %v", address, attempts, time.Since(start), err)
		}
	})
}

func TestDialOrderedStops(t *testing.T) {
	routes := []string{"a:22", "b:22"}
	for _, tc := range []struct {
		name  string
		want  error
		count int
	}{
		{"expired", context.DeadlineExceeded, 0},
		{"cancelled", context.Canceled, 1},
		{"exhausted", errors.New("connection refused"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			deadline := time.Now().Add(time.Second)
			if tc.count == 0 {
				deadline = time.Now()
			}
			attempts := 0
			dial := func(context.Context, string, string) (net.Conn, error) {
				attempts++
				if tc.want == context.Canceled {
					cancel()
					return nil, errors.New("interrupted")
				}
				return nil, tc.want
			}
			conn, address, err := dialOrdered(ctx, routes, deadline, dial)
			if conn != nil || address != "" || !errors.Is(err, tc.want) || attempts != tc.count {
				t.Fatalf("address %q after %d attempts, err = %v", address, attempts, err)
			}
		})
	}
}
