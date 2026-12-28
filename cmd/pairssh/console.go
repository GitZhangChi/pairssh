package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// A single connection has one working directory. Never read the next command
// into the remote channel before the previous command has returned its status.
func commandLoop(ctx context.Context, peer string, in io.Reader, diag io.Writer, execute func(string) int) int {
	interactive := false
	if file, ok := in.(*os.File); ok {
		info, err := file.Stat()
		interactive = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	if interactive {
		fmt.Fprintln(diag, help)
	}
	scanner := bufio.NewScanner(in)
	lines := make(chan string)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-done:
				return
			}
		}
	}()
	status := 0
	for {
		if interactive {
			fmt.Fprintf(diag, "%s> ", peer)
		}
		select {
		case <-ctx.Done():
			return 130
		case line, ok := <-lines:
			if !ok {
				if err := scanner.Err(); err != nil {
					fmt.Fprintln(diag, err)
					return 2
				}
				return status
			}
			switch strings.TrimSpace(line) {
			case "":
				continue
			case "help":
				fmt.Fprintln(diag, help)
				continue
			case "exit":
				return status
			}
			status = execute(line)
			if ctx.Err() != nil {
				return 130
			}
			if status == 255 || status != 0 && !interactive {
				return status
			}
		}
	}
}
