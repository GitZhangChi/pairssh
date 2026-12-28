//go:build windows

package termio

import (
	"context"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

func GetSize(f *os.File) (cols, rows uint32, ok bool) {
	if f == nil {
		return 0, 0, false
	}
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(windows.Handle(f.Fd()), &info); err != nil {
		return 0, 0, false
	}
	w := int(info.Window.Right - info.Window.Left + 1)
	h := int(info.Window.Bottom - info.Window.Top + 1)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return uint32(w), uint32(h), true
}

func MakeRaw(in, out *os.File) (func(), error) {
	inHandle := windows.Handle(in.Fd())
	var inOrig uint32
	if err := windows.GetConsoleMode(inHandle, &inOrig); err != nil {
		return nil, err
	}
	inRaw := inOrig &^ (windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_OUTPUT)
	inRaw |= windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	if err := windows.SetConsoleMode(inHandle, inRaw); err != nil {
		return nil, err
	}

	var outHandle windows.Handle
	var outOrig uint32
	outChanged := false
	if out != nil {
		outHandle = windows.Handle(out.Fd())
		if err := windows.GetConsoleMode(outHandle, &outOrig); err == nil {
			outRaw := outOrig | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING | windows.DISABLE_NEWLINE_AUTO_RETURN
			if err := windows.SetConsoleMode(outHandle, outRaw); err == nil {
				outChanged = true
			}
		}
	}

	return sync.OnceFunc(func() {
		_ = windows.SetConsoleMode(inHandle, inOrig)
		if outChanged {
			_ = windows.SetConsoleMode(outHandle, outOrig)
		}
	}), nil
}

func WatchResize(ctx context.Context, f *os.File) <-chan WindowSize {
	ch := make(chan WindowSize, 4)
	if f == nil {
		close(ch)
		return ch
	}
	go func() {
		defer close(ch)
		lastCols, lastRows, _ := GetSize(f)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cols, rows, ok := GetSize(f)
				if !ok || (cols == lastCols && rows == lastRows) {
					continue
				}
				lastCols, lastRows = cols, rows
				select {
				case ch <- WindowSize{Cols: cols, Rows: rows}:
				default:
				}
			}
		}
	}()
	return ch
}
