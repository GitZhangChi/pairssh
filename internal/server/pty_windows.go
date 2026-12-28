//go:build windows

package server

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procUpdateProcThreadAttribute = modKernel32.NewProc("UpdateProcThreadAttribute")
)

type windowsPTY struct {
	hpc       windows.Handle
	process   windows.Handle
	inWrite   *os.File
	outRead   *os.File
	done      chan int
	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	hpcOnce   sync.Once
	waitOnce  sync.Once
	code      int
}

func startPTY(cmd *exec.Cmd, cols, rows uint32) (ptySession, error) {
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, err
	}
	coord := windows.Coord{X: int16(min(cols, 0x7fff)), Y: int16(min(rows, 0x7fff))}
	var hpc windows.Handle
	if err := windows.CreatePseudoConsole(coord, inRead, outWrite, 0, &hpc); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
		return nil, errPTYUnsupported
	}
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}
	defer attrList.Delete()

	r1, _, callErr := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(hpc),
		unsafe.Sizeof(hpc),
		0,
		0,
	)
	if r1 == 0 {
		windows.ClosePseudoConsole(hpc)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, callErr
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrList.List()

	var cmdLine string
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		cmdLine = cmd.SysProcAttr.CmdLine
	} else {
		cmdLine = windows.ComposeCommandLine(cmd.Args)
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}
	var appPtr *uint16
	if cmd.Path != "" {
		appPtr, err = windows.UTF16PtrFromString(cmd.Path)
		if err != nil {
			windows.ClosePseudoConsole(hpc)
			_ = windows.CloseHandle(inWrite)
			_ = windows.CloseHandle(outRead)
			return nil, err
		}
	}
	var dirPtr *uint16
	if cmd.Dir != "" {
		dirPtr, err = windows.UTF16PtrFromString(cmd.Dir)
		if err != nil {
			windows.ClosePseudoConsole(hpc)
			_ = windows.CloseHandle(inWrite)
			_ = windows.CloseHandle(outRead)
			return nil, err
		}
	}
	envBlock := utf16EnvBlock(cmd.Env)
	var envPtr *uint16
	if len(envBlock) > 0 {
		envPtr = &envBlock[0]
	}

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(appPtr, cmdLinePtr, nil, nil, false, flags, envPtr, dirPtr, &si.StartupInfo, &pi); err != nil {
		windows.ClosePseudoConsole(hpc)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)

	p := &windowsPTY{
		hpc:     hpc,
		process: pi.Process,
		inWrite: os.NewFile(uintptr(inWrite), "conpty-in"),
		outRead: os.NewFile(uintptr(outRead), "conpty-out"),
		done:    make(chan int, 1),
	}
	go func() {
		_, _ = windows.WaitForSingleObject(p.process, windows.INFINITE)
		var ec uint32
		code := 1
		if windows.GetExitCodeProcess(p.process, &ec) == nil {
			if ec < 256 {
				code = int(ec)
			} else {
				code = 1
			}
		}
		p.closeConsole()
		p.done <- code
	}()
	return p, nil
}

func utf16EnvBlock(env []string) []uint16 {
	if len(env) == 0 {
		return nil
	}
	var out []uint16
	for _, entry := range env {
		out = append(out, utf16.Encode([]rune(entry))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func (p *windowsPTY) closeConsole() {
	p.hpcOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		windows.ClosePseudoConsole(p.hpc)
		p.mu.Unlock()
	})
}

func (p *windowsPTY) Read(b []byte) (int, error) {
	n, err := p.outRead.Read(b)
	if err != nil && (errors.Is(err, os.ErrClosed) || errors.Is(err, windows.ERROR_BROKEN_PIPE)) {
		return n, io.EOF
	}
	return n, err
}

func (p *windowsPTY) Write(b []byte) (int, error) {
	return p.inWrite.Write(b)
}

func (p *windowsPTY) Resize(cols, rows uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(p.hpc, windows.Coord{X: int16(min(cols, 0x7fff)), Y: int16(min(rows, 0x7fff))})
}

func (p *windowsPTY) Kill() {
	_ = windows.TerminateProcess(p.process, 1)
	p.closeConsole()
}

func (p *windowsPTY) Close() error {
	var err error
	p.closeOnce.Do(func() {
		p.closeConsole()
		err = errors.Join(p.inWrite.Close(), p.outRead.Close(), windows.CloseHandle(p.process))
	})
	return err
}

func (p *windowsPTY) Wait() int {
	p.waitOnce.Do(func() {
		p.code = <-p.done
	})
	return p.code
}
