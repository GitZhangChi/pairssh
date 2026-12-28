//go:build darwin

package server

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func openPTY() (*os.File, *os.File, error) {
	masterFD, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(masterFD), unix.TIOCPTYGRANT, 0); errno != 0 {
		_ = unix.Close(masterFD)
		return nil, nil, errno
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(masterFD), unix.TIOCPTYUNLK, 0); errno != 0 {
		_ = unix.Close(masterFD)
		return nil, nil, errno
	}
	var buf [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(masterFD), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		_ = unix.Close(masterFD)
		return nil, nil, errno
	}
	slavePath := unix.ByteSliceToString(buf[:])
	slaveFD, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = unix.Close(masterFD)
		return nil, nil, err
	}
	return os.NewFile(uintptr(masterFD), "/dev/ptmx"), os.NewFile(uintptr(slaveFD), slavePath), nil
}
