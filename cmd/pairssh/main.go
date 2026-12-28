// Command pairssh uses a paired SSH identity for interactive and scripted sessions.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/GitZhangChi/pairssh/internal/client"
	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/termio"
	"github.com/GitZhangChi/pairssh/internal/version"
)

const help = "hostname | whoami | pwd | cd 路径 | ls [路径] | cat 路径 | echo 文本 | exit"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in io.Reader, out, diag io.Writer) int {
	entry := time.Now()
	f := flag.NewFlagSet("pairssh", flag.ContinueOnError)
	f.SetOutput(diag)
	dir := f.String("dir", config.Directory(), "本机配置目录")
	initKeys := f.Bool("init", false, "在本机生成缺少的密钥，只输出两把公钥")
	key := f.String("key", "", "与 -init 一起使用，只输出 host 或 client 的公钥")
	check := f.Bool("check", false, "离线验证客户端配置和身份")
	showVersion := f.Bool("version", false, "打印版本并退出")
	timing := f.Bool("time", false, "打印全新连接和命令耗时")
	trace := f.Bool("trace", false, "在 stderr 输出单条命令的分段计时（JSON，与 -time 互斥）")
	jsonLines := f.Bool("jsonl", false, "复用连接，按行读取 JSON 命令并逐条返回 JSON 结果")
	timeout := f.Duration("timeout", 10*time.Second, "连接或单条内置命令超时")
	service := f.String("service", "", "请求已注册的 SSH 子系统")
	shellMode := f.Bool("sh", false, "使用远端系统 Shell 或通用命令执行（需服务端授权）")
	builtinMode := f.Bool("builtin", false, "强制使用内置受限只读命令模式")
	forcePTY := f.Bool("t", false, "强制分配远端 PTY 终端（启用 Shell 模式）")
	disablePTY := f.Bool("T", false, "禁用远端 PTY 终端分配")
	f.Usage = func() { fmt.Fprintln(diag, "用法  pairssh [选项] 设备 [命令]\n"+help); f.PrintDefaults() }
	if err := f.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	wantShellFlag := *shellMode || *forcePTY || *disablePTY
	modes := 0
	for _, selected := range []bool{*initKeys, *check, *showVersion, *jsonLines, *trace, *service != ""} {
		if selected {
			modes++
		}
	}
	offline := *initKeys || *check || *showVersion
	if modes > 1 || offline && (f.NArg() != 0 || *timing || wantShellFlag || *builtinMode) ||
		(*shellMode && *builtinMode) || (*forcePTY && *disablePTY) || (*builtinMode && (*forcePTY || *disablePTY)) ||
		(wantShellFlag && (*jsonLines || *trace || *service != "")) ||
		(*builtinMode && (*jsonLines || *service != "")) ||
		*key != "" && (!*initKeys || (*key != "host" && *key != "client")) ||
		*trace && (*timing || f.NArg() < 2) || *jsonLines && (*timing || f.NArg() != 1) {
		f.Usage()
		return 2
	}
	if *showVersion {
		fmt.Fprintln(out, "pairssh", version.Version)
		return 0
	}
	if *initKeys {
		keys, err := config.Init(*dir)
		if err == nil {
			switch *key {
			case "host":
				_, err = fmt.Fprintln(out, keys.Host)
			case "client":
				_, err = fmt.Fprintln(out, keys.Client)
			default:
				err = json.NewEncoder(out).Encode(keys)
			}
		}
		if err != nil {
			fmt.Fprintln(diag, err)
			return 1
		}
		return 0
	}
	if *check {
		cfg, err := config.Load(*dir)
		if err != nil {
			fmt.Fprintln(diag, err)
			return 2
		}
		count := 0
		for _, p := range cfg.Peers {
			if p.Address != "" {
				count++
			}
		}
		if count == 0 {
			fmt.Fprintln(diag, "未设置出站设备，请使用 pairsshd -check 检查服务端配置")
			return 2
		}
		if _, err := cfg.Signer(false); err != nil {
			fmt.Fprintln(diag, err)
			return 2
		}
		fmt.Fprintf(out, "客户端配置有效，可连接 %d 个对端\n", count)
		return 0
	}
	if f.NArg() < 1 || *timeout <= 0 || (*service != "" && f.NArg() != 1) {
		f.Usage()
		return 2
	}
	command := strings.Join(f.Args()[1:], " ")
	if wantShellFlag {
		if err := client.ValidateShellCommandLength(command); err != nil {
			fmt.Fprintln(diag, err)
			return 2
		}
	}
	load := time.Now()
	profile, err := client.Load(*dir)
	if err != nil {
		if !wantShellFlag {
			if cmdErr := client.ValidateCommandLength(command); cmdErr != nil {
				fmt.Fprintln(diag, cmdErr)
				return 2
			}
		}
		fmt.Fprintln(diag, err)
		return 2
	}
	useShell := false
	if *service == "" && !*jsonLines && !*trace && !*builtinMode {
		useShell = wantShellFlag || profile.PeerShell(f.Arg(0))
	}
	if useShell {
		if err := client.ValidateShellCommandLength(command); err != nil {
			fmt.Fprintln(diag, err)
			return 2
		}
	} else {
		if err := client.ValidateCommandLength(command); err != nil {
			fmt.Fprintln(diag, err)
			return 2
		}
	}
	// Ctrl+C closes the socket. Report an interrupt consistently, without
	// printing the resulting transport error as a network failure.
	result := func(code int, err error) int {
		if ctx.Err() == context.Canceled {
			return 130
		}
		if err != nil {
			fmt.Fprintln(diag, err)
		}
		return code
	}
	start := time.Now()
	conn, err := profile.Dial(ctx, f.Arg(0), *timeout)
	if err != nil {
		return result(255, err)
	}
	connected := time.Now()
	var traceOut *timedOutput
	if *trace {
		traceOut = &timedOutput{Writer: out, entry: entry, load: load, dial: start, connected: connected}
		out = traceOut
		defer traceOut.report(diag, conn)
	}
	defer conn.Close()
	if *timing {
		fmt.Fprintln(diag, "连接和公钥认证", time.Since(start).Round(time.Microsecond))
	}
	if *service != "" {
		return result(conn.Service(*service, in, out, diag, 55*time.Minute))
	}
	if *jsonLines {
		return jsonLoop(ctx, in, out, diag, func(line string, stdout, stderr io.Writer) (int, error) {
			return conn.Run(line, stdout, stderr, *timeout)
		})
	}
	if useShell {
		inFile, _ := in.(*os.File)
		outFile, _ := out.(*os.File)
		stdinTTY := termio.IsTerminal(inFile)
		usePTY := *forcePTY || (!*disablePTY && command == "" && stdinTTY)
		opts := client.ShellOptions{
			Command: command,
			PTY:     usePTY,
			Term:    os.Getenv("TERM"),
			Env:     forwardEnv(),
		}
		sessCtx, cancelSess := context.WithCancel(ctx)
		defer cancelSess()
		if usePTY {
			ttyFile := outFile
			if !termio.IsTerminal(ttyFile) {
				ttyFile = inFile
			}
			if cols, rows, ok := termio.GetSize(ttyFile); ok {
				opts.Cols, opts.Rows = cols, rows
			}
			if stdinTTY {
				restore, err := termio.MakeRaw(inFile, outFile)
				if err == nil {
					defer restore()
				}
			}
			opts.Resize = termio.WatchResize(sessCtx, ttyFile)
		}
		t := time.Now()
		code := result(conn.Shell(sessCtx, opts, in, out, diag))
		if *timing {
			fmt.Fprintf(diag, "命令耗时 %s，累计 %s，退出码 %d\n", time.Since(t).Round(time.Microsecond), time.Since(start).Round(time.Microsecond), code)
		}
		return code
	}
	execute := func(line string) int {
		t := time.Now()
		code := result(conn.Run(line, out, diag, *timeout))
		if traceOut != nil {
			traceOut.command, traceOut.done = t, time.Now()
		}
		if *timing {
			fmt.Fprintf(diag, "命令耗时 %s，累计 %s，退出码 %d\n", time.Since(t).Round(time.Microsecond), time.Since(start).Round(time.Microsecond), code)
		}
		return code
	}
	if f.NArg() > 1 {
		return execute(command)
	}
	return commandLoop(ctx, f.Arg(0), in, diag, execute)
}

func forwardEnv() map[string]string {
	env := make(map[string]string, 6)
	for _, key := range []string{"TERM", "COLORTERM", "NO_COLOR", "LANG", "LC_ALL", "LC_CTYPE"} {
		if v := os.Getenv(key); v != "" {
			env[key] = v
		}
	}
	return env
}
