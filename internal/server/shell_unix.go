//go:build unix

package server

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/GitZhangChi/pairssh/internal/config"
	"golang.org/x/sys/unix"
)

func envKey(k string) string { return k }

func resolveUnixShell(cfg *config.ShellConfig) string {
	if cfg != nil && cfg.Program != "" {
		return cfg.Program
	}
	if sh := os.Getenv("SHELL"); filepath.IsAbs(sh) && isExecutable(sh) {
		return sh
	}
	if _, sh := passwdEntry(os.Getuid()); filepath.IsAbs(sh) && isExecutable(sh) {
		return sh
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/ash", "/bin/sh"} {
		if isExecutable(candidate) {
			return candidate
		}
	}
	return "/bin/sh"
}

func isExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0111 != 0
}

func passwdEntry(uid int) (home, shell string) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", ""
	}
	defer f.Close()
	want := strconv.Itoa(uid)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ":")
		if len(parts) >= 7 && parts[2] == want {
			return strings.TrimSpace(parts[5]), strings.TrimSpace(parts[6])
		}
	}
	return "", ""
}

func resolveUnixHome() string {
	envHome := os.Getenv("HOME")
	if pwHome, _ := passwdEntry(os.Getuid()); pwHome != "" && (envHome == "" || envHome == "/") {
		if st, err := os.Stat(pwHome); err == nil && st.IsDir() {
			return pwHome
		}
	}
	return homeDir()
}

func buildShellCommand(ctx context.Context, cfg *config.ShellConfig, command string, interactive bool, extraEnv []string) (*exec.Cmd, error) {
	prog := resolveUnixShell(cfg)
	var args []string
	if command != "" {
		execArgs := []string{"-c"}
		if cfg != nil && len(cfg.Exec) > 0 {
			execArgs = cfg.Exec
		}
		args = append(append([]string{}, execArgs...), command)
	} else if cfg != nil && len(cfg.Args) > 0 {
		args = append([]string{}, cfg.Args...)
	} else if interactive {
		switch filepath.Base(prog) {
		case "sh", "ash", "dash", "bash", "zsh", "fish", "ksh":
			args = []string{"-l"}
		}
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	dir := resolveUnixHome()
	if dir != "" {
		cmd.Dir = dir
	}
	defaults := []string{"SHELL=" + prog}
	if dir != "" {
		defaults = append(defaults, "HOME="+dir)
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		if os.Getenv("USER") == "" {
			defaults = append(defaults, "USER="+u.Username)
		}
		if os.Getenv("LOGNAME") == "" {
			defaults = append(defaults, "LOGNAME="+u.Username)
		}
	}
	cmd.Env = mergeEnv(os.Environ(), append(defaults, extraEnv...))
	return cmd, nil
}

func preparePipedCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
}

func exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var e *exec.ExitError
	if errors.As(err, &e) {
		if ws, ok := e.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				code := 128 + int(ws.Signal())
				if code > 255 {
					return 255
				}
				return code
			}
		}
		if code := e.ExitCode(); code >= 0 && code < 256 {
			return code
		}
	}
	return 1
}
