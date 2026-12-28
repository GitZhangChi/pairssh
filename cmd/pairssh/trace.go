package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
)

// Only the session's stdout pump writes here. Session.Run waits for it
// before the caller reads the timestamps. Never record the payload.
type timedOutput struct {
	io.Writer
	entry, load, dial, connected time.Time
	command, first, last, done   time.Time
}

func (w *timedOutput) Write(p []byte) (int, error) {
	if w.first.IsZero() {
		w.first = time.Now()
	}
	n, err := w.Writer.Write(p)
	w.last = time.Now()
	return n, err
}

// Called after Close. Only the two wall-clock anchors are for correlation
// with an external process timer. Durations use the monotonic clock.
func (w *timedOutput) report(diag io.Writer, c *client.Client) {
	end := time.Now()
	fields := map[string]int64{
		"entry_unix_us": w.entry.UnixMicro(),
		"end_unix_us":   end.UnixMicro(),
		"config_us":     w.dial.Sub(w.load).Microseconds(),
		"keys_setup_us": c.TCPStart.Sub(w.dial).Microseconds(),
		"tcp_us":        c.SSHStart.Sub(c.TCPStart).Microseconds(),
		"ssh_auth_us":   w.connected.Sub(c.SSHStart).Microseconds(),
		"command_us":    w.done.Sub(w.command).Microseconds(),
		"close_us":      end.Sub(w.done).Microseconds(),
		"total_us":      end.Sub(w.entry).Microseconds(),
	}
	if !w.first.IsZero() {
		fields["first_stdout_us"] = w.first.Sub(w.command).Microseconds()
		fields["stdout_us"] = w.last.Sub(w.first).Microseconds()
		fields["status_tail_us"] = w.done.Sub(w.last).Microseconds()
	}
	_ = json.NewEncoder(diag).Encode(fields)
}
