//go:build linux || darwin

package server

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

type unixPTY struct {
	master    *os.File
	cmd       *exec.Cmd
	mu        sync.Mutex
	closed    bool
	reaped    bool
	closeOnce sync.Once
	waitOnce  sync.Once
	code      int
}

func startPTY(cmd *exec.Cmd, cols, rows uint32) (ptySession, error) {
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	if err := setWinsize(master, cols, rows); err != nil {
		_ = master.Close()
		_ = slave.Close()
		return nil, err
	}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	if err := cmd.Start(); err != nil {
		_ = master.Close()
		_ = slave.Close()
		return nil, err
	}
	_ = slave.Close()
	return &unixPTY{master: master, cmd: cmd}, nil
}

func setWinsize(f *os.File, cols, rows uint32) error {
	ws := &unix.Winsize{
		Col: uint16(min(cols, 0xffff)),
		Row: uint16(min(rows, 0xffff)),
	}
	return unix.IoctlSetWinsize(int(f.Fd()), unix.TIOCSWINSZ, ws)
}

func (p *unixPTY) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil && (errors.Is(err, unix.EIO) || errors.Is(err, os.ErrClosed)) {
		return n, io.EOF
	}
	return n, err
}

func (p *unixPTY) Write(b []byte) (int, error) {
	return p.master.Write(b)
}

func (p *unixPTY) Resize(cols, rows uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return os.ErrClosed
	}
	return setWinsize(p.master, cols, rows)
}

func (p *unixPTY) Kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reaped || p.cmd.Process == nil {
		return
	}
	_ = unix.Kill(-p.cmd.Process.Pid, unix.SIGHUP)
	_ = unix.Kill(-p.cmd.Process.Pid, unix.SIGKILL)
}

func (p *unixPTY) Close() error {
	var err error
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		err = p.master.Close()
		p.mu.Unlock()
	})
	return err
}

func (p *unixPTY) Wait() int {
	p.waitOnce.Do(func() {
		err := p.cmd.Wait()
		p.mu.Lock()
		p.reaped = true
		p.mu.Unlock()
		p.code = exitStatus(err)
	})
	return p.code
}
