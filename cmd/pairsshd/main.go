// Command pairsshd runs a paired SSH endpoint in the foreground.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/server"
	"github.com/GitZhangChi/pairssh/internal/version"
)

func main() {
	directory := flag.String("dir", config.Directory(), "配置目录")
	check := flag.Bool("check", false, "验证配置并退出")
	showVersion := flag.Bool("version", false, "打印版本并退出")
	flag.Parse()
	if flag.NArg() != 0 || (*showVersion && *check) {
		flag.Usage()
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println("pairsshd", version.Version)
		return
	}
	cfg, err := config.Load(*directory)
	if err != nil {
		log.Fatal(err)
	}
	srv, err := server.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	if *check {
		log.Print("配置有效")
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	waiting := false
	for {
		listener, err := net.Listen("tcp", cfg.ListenAddress())
		if err == nil {
			log.Printf("PairSSH 已监听 %s", listener.Addr())
			if err = srv.Serve(ctx, listener); err != nil {
				log.Fatal(err)
			}
			return
		}
		// A laptop may be offline when its login service starts.
		if !os.IsTimeout(err) && !isUnavailable(err) {
			log.Fatal(err)
		}
		if !waiting {
			log.Printf("监听地址尚不可用，每 15 秒重试 %v", err)
			waiting = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}
