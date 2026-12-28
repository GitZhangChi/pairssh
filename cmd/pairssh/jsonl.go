package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/GitZhangChi/pairssh/internal/wire"
)

// Read exactly one field. Decoding directly into a struct would also accept
// duplicate keys and case-insensitive matches, making the command ambiguous.
func jsonCommand(line string) (string, bool) {
	if !utf8.ValidString(line) {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(line))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	if tok, err := dec.Token(); err != nil || tok != "command" {
		return "", false
	}
	var cmd string
	if dec.Decode(&cmd) != nil || len(cmd) > wire.MaxCommandBytes || strings.TrimSpace(cmd) == "" || !wire.SafeLine(cmd) {
		return "", false
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", false
	}
	_, err := dec.Token()
	return cmd, err == io.EOF
}

// A peer controls the output volume. Bound both streams before encoding,
// even if the transport reports a normal exit after a failed write.
type jsonOutput struct {
	buf      strings.Builder
	overflow bool
}

func (w *jsonOutput) Write(p []byte) (int, error) {
	if w.overflow || len(p) > wire.MaxOutputBytes-w.buf.Len() {
		w.overflow = true
		return 0, io.ErrShortWrite
	}
	return w.buf.Write(p)
}

type jsonReply struct {
	Status int    `json:"status"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// A command failure is a reply. An invalid request or transport failure
// ends the stream without reporting partial output or replaying commands.
func jsonLoop(ctx context.Context, in io.Reader, out, diag io.Writer, execute func(string, io.Writer, io.Writer) (int, error)) int {
	// A script can stop reading while a large reply is in flight. On
	// interruption release the CLI pipes as well as the SSH connection.
	for _, stream := range []any{in, out} {
		if pipe, ok := stream.(io.Closer); ok {
			stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
			defer stop()
		}
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	return lineLoop(ctx, in, diag, func(line string) (int, bool) {
		cmd, ok := jsonCommand(line)
		if !ok {
			fmt.Fprintln(diag, "JSONL 请求无效，需要单个 command 字段和一行有效命令")
			return 2, false
		}
		var stdout, stderr jsonOutput
		code, err := execute(cmd, &stdout, &stderr)
		if ctx.Err() != nil {
			return 130, false
		}
		reply := jsonReply{code, stdout.buf.String(), stderr.buf.String()}
		if err != nil || code < 0 || code >= 255 || stdout.overflow || stderr.overflow ||
			!utf8.ValidString(reply.Stdout) || !utf8.ValidString(reply.Stderr) {
			fmt.Fprintln(diag, "JSONL 命令传输失败或返回数据无效")
			return 255, false
		}
		if err := encoder.Encode(reply); err != nil {
			if ctx.Err() != nil {
				return 130, false
			}
			fmt.Fprintln(diag, "写入 JSONL 回复失败")
			return 255, false
		}
		return 0, true
	})
}
