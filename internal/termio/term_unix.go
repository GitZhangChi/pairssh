//go:build unix

package termio

import (
	"context"
	"os"
	"os/signal"
	"sync"

	"golang.org/x/sys/unix"
)

func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), ioctlReadTermios)
	return err == nil
}

func GetSize(f *os.File) (cols, rows uint32, ok bool) {
	if f == nil {
		return 0, 0, false
	}
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 {
		return 0, 0, false
	}
	return uint32(ws.Col), uint32(ws.Row), true
}

func MakeRaw(in, _ *os.File) (func(), error) {
	fd := int(in.Fd())
	orig, err := unix.IoctlGetTermios(fd, ioctlReadTermios)
	if err != nil {
		return nil, err
	}
	raw := *orig
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, ioctlWriteTermios, &raw); err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		_ = unix.IoctlSetTermios(fd, ioctlWriteTermios, orig)
	}), nil
}

func WatchResize(ctx context.Context, f *os.File) <-chan WindowSize {
	ch := make(chan WindowSize, 4)
	if f == nil {
		close(ch)
		return ch
	}
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, unix.SIGWINCH)
	go func() {
		defer signal.Stop(sig)
		defer close(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				cols, rows, ok := GetSize(f)
				if !ok {
					continue
				}
				select {
				case ch <- WindowSize{Cols: cols, Rows: rows}:
				default:
				}
			}
		}
	}()
	return ch
}
