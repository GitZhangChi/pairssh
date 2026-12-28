//go:build windows

package server

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/GitZhangChi/pairssh/internal/config"
)

func envKey(k string) string { return strings.ToUpper(k) }

func resolveWindowsCommandShell(cfg *config.ShellConfig) (string, []string, bool) {
	if cfg != nil && cfg.Program != "" {
		execArgs := cfg.Exec
		if len(execArgs) == 0 {
			execArgs = []string{"/C"}
		}
		base := strings.ToLower(filepath.Base(cfg.Program))
		return cfg.Program, execArgs, base == "cmd.exe" && len(execArgs) == 1 && strings.EqualFold(execArgs[0], "/C")
	}
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		if p, err := exec.LookPath("cmd.exe"); err == nil {
			comspec = p
		} else {
			comspec = `C:\Windows\System32\cmd.exe`
		}
	}
	return comspec, []string{"/C"}, true
}

func resolveWindowsInteractiveShell(cfg *config.ShellConfig) (string, []string) {
	if cfg != nil && cfg.Program != "" {
		return cfg.Program, append([]string{}, cfg.Args...)
	}
	for _, candidate := range []struct {
		name string
		args []string
	}{
		{"pwsh.exe", []string{"-NoLogo"}},
		{"powershell.exe", []string{"-NoLogo"}},
		{"cmd.exe", nil},
	} {
		if p, err := exec.LookPath(candidate.name); err == nil {
			return p, candidate.args
		}
	}
	return `C:\Windows\System32\cmd.exe`, nil
}

func buildShellCommand(ctx context.Context, cfg *config.ShellConfig, command string, _ bool, extraEnv []string) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if command != "" {
		prog, execArgs, rawCmd := resolveWindowsCommandShell(cfg)
		if rawCmd {
			cmd = exec.CommandContext(ctx, prog)
			cmd.SysProcAttr = &syscall.SysProcAttr{
				CmdLine: `"` + prog + `" /C ` + command,
			}
		} else {
			args := append(append([]string{}, execArgs...), command)
			cmd = exec.CommandContext(ctx, prog, args...)
		}
	} else {
		prog, args := resolveWindowsInteractiveShell(cfg)
		cmd = exec.CommandContext(ctx, prog, args...)
	}
	if dir := homeDir(); dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = mergeEnv(os.Environ(), extraEnv)
	return cmd, nil
}

func preparePipedCommand(_ *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func exitStatus(err error) int {
	if err == nil {
		return 0
	}
	var e *exec.ExitError
	if errors.As(err, &e) {
		if code := e.ExitCode(); code >= 0 && code < 256 {
			return code
		}
	}
	return 1
}
