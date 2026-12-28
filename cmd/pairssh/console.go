package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// Keep one input reader per process. Request the next line only after the
// previous handler has finished writing its reply. This also prevents a
// failed command from leaving the reader blocked waiting for another line.
func lineLoop(ctx context.Context, in io.Reader, diag io.Writer, handle func(string) (status int, more bool)) int {
	scanner := bufio.NewScanner(in)
	next := make(chan struct{})
	defer close(next)
	lines := make(chan string)
	go func() {
		defer close(lines)
		for range next {
			if !scanner.Scan() {
				return
			}
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()

	status := 0
	for ctx.Err() == nil {
		next <- struct{}{}
		select {
		case <-ctx.Done():
			return 130
		case line, ok := <-lines:
			if ctx.Err() != nil {
				return 130
			}
			if !ok {
				if scanner.Err() != nil {
					fmt.Fprintln(diag, "输入读取失败或单行过长")
					return 2
				}
				return status
			}
			var more bool
			status, more = handle(line)
			if !more && ctx.Err() == nil {
				return status
			}
		}
	}
	return 130
}

// A single connection has one working directory.
func commandLoop(ctx context.Context, peer string, in io.Reader, diag io.Writer, execute func(string) int) int {
	interactive := false
	if file, ok := in.(*os.File); ok {
		info, err := file.Stat()
		interactive = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	if interactive {
		fmt.Fprintln(diag, help)
		fmt.Fprintf(diag, "%s> ", peer)
	}
	status := 0
	return lineLoop(ctx, in, diag, func(line string) (int, bool) {
		switch strings.TrimSpace(line) {
		case "":
		case "help":
			fmt.Fprintln(diag, help)
		case "exit":
			return status, false
		default:
			status = execute(line)
			if status == 255 || status != 0 && !interactive {
				return status, false
			}
		}
		if interactive && ctx.Err() == nil {
			fmt.Fprintf(diag, "%s> ", peer)
		}
		return status, true
	})
}
