package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/GitZhangChi/pairssh/internal/wire"
)

func TestJSONLInteractive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	input, send := io.Pipe()
	recv, output := io.Pipe()
	defer input.Close()
	defer recv.Close()
	defer send.Close()
	defer output.Close()
	var diag bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- jsonLoop(ctx, input, output, &diag, func(cmd string, out, errOut io.Writer) (int, error) {
			switch cmd {
			case "cat missing":
				io.WriteString(errOut, "missing\n")
				return 1, nil
			case "cat status.txt":
				io.WriteString(out, "多行文本\n末尾无换行")
				return 0, nil
			case "cd daily":
				return 0, nil
			}
			return 2, nil
		})
	}()
	// A reader that blocks until EOF or prefetches the next request could
	// otherwise hang the entire test suite on these synchronous pipes.
	stop := context.AfterFunc(ctx, func() { input.Close(); recv.Close() })
	defer stop()
	reader := bufio.NewReader(recv)
	for _, tc := range []struct {
		cmd  string
		want jsonReply
	}{
		{"cat missing", jsonReply{Status: 1, Stderr: "missing\n"}},
		{"exit", jsonReply{Status: 2}},
		{"cd daily", jsonReply{}},
		{"cat status.txt", jsonReply{Stdout: "多行文本\n末尾无换行"}},
	} {
		if _, err := io.WriteString(send, `{"command":"`+tc.cmd+`"}`+"\r\n"); err != nil {
			t.Fatal(err)
		}
		got, err := reader.ReadString('\n')
		want, _ := json.Marshal(tc.want)
		if err != nil || got != string(want)+"\n" {
			t.Fatalf("reply %q, want %q, err=%v", got, want, err)
		}
	}
	send.Close()
	select {
	case code := <-done:
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("exit %d, stderr %q", code, diag.String())
		}
	case <-ctx.Done():
		t.Fatal("blocked after closing stdin")
	}
}

func TestJSONLInputValidation(t *testing.T) {
	valid := `{"command":"hostname"}`
	cmd := "echo " + strings.Repeat("a", wire.MaxCommandBytes-len("echo 中")) + "中"
	if got, ok := jsonCommand(`{"command":"` + cmd + `"}`); !ok || got != cmd {
		t.Fatal("rejected exact byte limit")
	}
	for _, line := range []string{
		"", "null", "{}", "[]", `{"command":null}`, `{"command":1}`, `{"command":{}}`,
		`{"command":" "}`, `{"Command":"pwd"}`, `{"other":true,"command":"pwd"}`,
		`{"command":"pwd","other":true}`, `{"command":"secret","command":"pwd"}`,
		`{"command":"pwd","\u0063ommand":"hostname"}`, `{"command":"pwd",}`,
		`{"command":"pwd"`, valid + valid, valid + "?", valid + "null",
		`{"command":"pwd\nhostname"}`, `{"command":"echo \t"}`, `{"command":"echo \r"}`,
		`{"command":"echo \u0000"}`, `{"command":"echo \u2028"}`, `{"command":"echo \u202e"}`,
		`{"command":"echo ` + "\xff" + `"}`, `{"command":"` + cmd + `!"}`,
		strings.Repeat(" ", 64<<10) + valid,
	} {
		var out, diag bytes.Buffer
		code := jsonLoop(t.Context(), strings.NewReader(line+"\n"+valid+"\n"), &out, &diag,
			func(string, io.Writer, io.Writer) (int, error) {
				t.Fatal("executed malformed input or continued after a protocol error")
				return 0, nil
			})
		if code != 2 || out.Len() != 0 || diag.Len() == 0 || strings.Contains(diag.String(), "secret") {
			t.Fatalf("%.40q: exit %d, stdout %q, stderr %q", line, code, out.String(), diag.String())
		}
	}
}

func TestJSONLStopsOnFailure(t *testing.T) {
	const input = "{\"command\":\"echo secret\"}\n{\"command\":\"pwd\"}\n"
	for _, failure := range []string{"transport", "status", "invalid UTF-8", "overflow", "canceled", "output"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var out, diag bytes.Buffer
			var w io.Writer = &out
			if failure == "output" {
				r, pipe := io.Pipe()
				r.Close()
				defer pipe.Close()
				w = pipe
			}
			calls := 0
			code := jsonLoop(ctx, strings.NewReader(input), w, &diag, func(cmd string, stdout, stderr io.Writer) (int, error) {
				calls++
				io.WriteString(stdout, "partial")
				switch failure {
				case "transport":
					return 0, errors.New(cmd)
				case "status":
					return 255, nil
				case "invalid UTF-8":
					stdout.Write([]byte{0xff})
				case "overflow":
					if _, err := stderr.Write(make([]byte, wire.MaxOutputBytes+1)); err == nil {
						t.Fatal("accepted oversized diagnostic")
					}
				case "canceled":
					cancel()
				}
				return 0, nil
			})
			want := 255
			if failure == "canceled" {
				want = 130
			}
			if code != want || calls != 1 || out.Len() != 0 || strings.Contains(diag.String(), "secret") {
				t.Fatalf("exit=%d calls=%d stdout=%q stderr=%q", code, calls, out.String(), diag.String())
			}
		})
	}
}

func TestJSONLInterruptBlockedReply(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	stop := time.AfterFunc(5*time.Second, func() { r.Close() })
	defer stop.Stop()
	done := make(chan int, 1)
	go func() {
		requests := strings.NewReader(strings.Repeat("{\"command\":\"pwd\"}\n", 2))
		done <- jsonLoop(ctx, requests, w, io.Discard, func(string, io.Writer, io.Writer) (int, error) {
			return 0, nil
		})
	}()
	// Consume one byte, then leave the writer blocked until cancellation.
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Fatalf("interrupted reply returned %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reply remained blocked after cancellation")
	}
}
