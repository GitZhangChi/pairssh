// Package server accepts SSH sessions from paired devices on approved networks.
package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GitZhangChi/pairssh/internal/builtin"
	"github.com/GitZhangChi/pairssh/internal/config"
	"github.com/GitZhangChi/pairssh/internal/identity"
	"github.com/GitZhangChi/pairssh/internal/wire"
	"golang.org/x/crypto/ssh"
)

type grant struct {
	key   ssh.PublicKey
	from  sources
	shell bool
}

type Server struct {
	cfg     *config.Config
	ssh     *ssh.ServerConfig
	sources sources
	grants  map[string]grant
}

type sources []netip.Prefix

func (allowed sources) contains(addr netip.Addr) bool {
	for _, prefix := range allowed {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func New(c *config.Config) (*Server, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.ListenAddress() == "" {
		return nil, errors.New("纯客户端配置不能启动服务，请指定 listen、share 和入站授权")
	}
	host, err := c.Signer(true)
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(c.Share)
	if err != nil || !st.IsDir() {
		return nil, errors.New("共享目录不存在或不是普通目录")
	}
	root, err := filepath.EvalSymlinks(c.Share)
	if err != nil {
		return nil, err
	}
	dir, err := filepath.EvalSymlinks(c.Dir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, dir)
	if err == nil && filepath.IsLocal(rel) {
		return nil, errors.New("共享目录不能包含配置目录")
	}
	s := &Server{cfg: c, grants: make(map[string]grant)}
	for name, p := range c.Peers {
		if p.Client == "" {
			continue
		}
		key, err := identity.ParsePublic(p.Client)
		if err != nil {
			return nil, err
		}
		from := c.SourcePrefixes(p)
		s.grants[name] = grant{key: key, from: from, shell: p.Shell}
		s.sources = append(s.sources, from...)
	}
	s.ssh = &ssh.ServerConfig{
		Config: wire.Algorithms(), ServerVersion: wire.Version, MaxAuthTries: 3,
		PublicKeyAuthAlgorithms: []string{ssh.KeyAlgoED25519},
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			// Passing the cheap pre-handshake filter for one peer must never
			// grant access to a different peer's identity or services.
			peer, ok := s.grants[meta.User()]
			addr, tcp := meta.RemoteAddr().(*net.TCPAddr)
			if !ok || !tcp || !peer.from.contains(addr.AddrPort().Addr().Unmap()) ||
				!bytes.Equal(peer.key.Marshal(), key.Marshal()) {
				return nil, errors.New("拒绝未配对的设备")
			}
			return &ssh.Permissions{}, nil
		},
	}
	s.ssh.AddHostKey(host)
	return s, nil
}

// Serve stops accepting new connections and drains workers when ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	var workers sync.WaitGroup
	ctx, cancel := context.WithCancel(ctx)
	defer workers.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	slots := make(chan struct{}, 24)
	for {
		raw, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		tcp, ok := raw.RemoteAddr().(*net.TCPAddr)
		if !ok || !s.sources.contains(tcp.AddrPort().Addr().Unmap()) {
			raw.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-slots }()
				s.handle(ctx, raw)
			}()
		default:
			raw.Close()
		}
	}
}

func (s *Server) handle(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(raw, s.ssh)
	if err != nil {
		log.Print("SSH 握手失败")
		return
	}
	defer conn.Close()
	shellAllowed := s.grants[conn.User()].shell
	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()
	if shellAllowed {
		_ = raw.SetDeadline(time.Time{})
		go keepaliveLoop(connCtx, conn)
	} else {
		_ = raw.SetDeadline(time.Now().Add(time.Hour))
	}
	log.Printf("设备 %s 已连接", conn.User())
	go handleGlobalRequests(requests)
	sess, err := builtin.New(s.cfg.Share)
	if err != nil {
		return
	}
	defer sess.Close()
	// One request at a time keeps the virtual working directory coherent.
	for incoming := range channels {
		if incoming.ChannelType() == wire.ExecChannel {
			openExec(sess, incoming)
			continue
		}
		if incoming.ChannelType() != "session" || len(incoming.ExtraData()) != 0 {
			_ = incoming.Reject(ssh.Prohibited, "不支持该通道")
			continue
		}
		ch, reqs, err := incoming.Accept()
		if err != nil {
			return
		}
		s.session(connCtx, conn, sess, ch, reqs, shellAllowed)
	}
}

// The v3 channel bundles one built-in command with the open request. It
// never reaches the external subsystem dispatcher, even for a service name.
func openExec(b *builtin.Session, incoming ssh.NewChannel) {
	var request wire.Request
	data := incoming.ExtraData()
	if len(data) > 4+wire.MaxCommandBytes || ssh.Unmarshal(data, &request) != nil {
		_ = incoming.Reject(ssh.Prohibited, "命令格式无效")
		return
	}
	ch, reqs, err := incoming.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)
	execBuiltin(b, ch, request.Value)
}

func execBuiltin(b *builtin.Session, ch ssh.Channel, line string) {
	out, diag, code := b.Run(line)
	if len(out) > 0 {
		if _, err := ch.Write(out); err != nil {
			return
		}
	}
	if len(diag) > 0 {
		if _, err := ch.Stderr().Write(diag); err != nil {
			return
		}
	}
	sendStatus(ch, code)
}

func sendStatus(ch ssh.Channel, status int) {
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(wire.Exit{Status: uint32(status)}))
}

func (s *Server) session(ctx context.Context, conn *ssh.ServerConn, b *builtin.Session, ch ssh.Channel, reqs <-chan *ssh.Request, shellAllowed bool) {
	defer ch.Close()
	user := conn.User()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var pty *wire.PtyReq
	var extraEnv []string
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case req, ok := <-reqs:
			if !ok {
				return
			}
			switch req.Type {
			case "pty-req":
				if !shellAllowed {
					_ = req.Reply(false, nil)
					continue
				}
				parsed, ok := parsePtyReq(req.Payload)
				if !ok {
					_ = req.Reply(false, nil)
					continue
				}
				pty = parsed
				_ = req.Reply(true, nil)
				continue
			case "window-change":
				if !shellAllowed || pty == nil {
					_ = req.Reply(false, nil)
					continue
				}
				if cols, rows, ok := parseWindowChange(req.Payload); ok {
					pty.Columns, pty.Rows = cols, rows
					_ = req.Reply(true, nil)
				} else {
					_ = req.Reply(false, nil)
				}
				continue
			case "env":
				if !shellAllowed {
					_ = req.Reply(false, nil)
					continue
				}
				if kv, ok := parseEnvReq(req.Payload); ok {
					extraEnv = append(extraEnv, kv)
					_ = req.Reply(true, nil)
				} else {
					_ = req.Reply(false, nil)
				}
				continue
			case "shell":
				if !shellAllowed {
					_ = req.Reply(false, nil)
					return
				}
				if err := req.Reply(true, nil); err != nil {
					return
				}
				log.Printf("设备 %s 打开交互式 Shell", user)
				sendStatus(ch, runShell(ctx, ch, reqs, "", pty, extraEnv, s.cfg.Shell))
				return
			case wire.ShellExecRequest:
				if !shellAllowed {
					_ = req.Reply(false, nil)
					return
				}
				var request wire.Request
				if len(req.Payload) > 4+wire.MaxShellCommandBytes || ssh.Unmarshal(req.Payload, &request) != nil ||
					request.Value == "" || strings.ContainsRune(request.Value, 0) {
					_ = req.Reply(false, nil)
					return
				}
				if err := req.Reply(true, nil); err != nil {
					return
				}
				log.Printf("设备 %s 执行 Shell 命令", user)
				sendStatus(ch, runShell(ctx, ch, reqs, request.Value, pty, extraEnv, s.cfg.Shell))
				return
			case "exec", "subsystem":
				var request wire.Request
				if len(req.Payload) > 4+wire.MaxCommandBytes || ssh.Unmarshal(req.Payload, &request) != nil {
					_ = req.Reply(false, nil)
					continue
				}
				service, allowed := s.cfg.Services[request.Value]
				if req.Type == "subsystem" && (!allowed || !slices.Contains(service.Allow, user)) {
					_ = req.Reply(false, nil)
					return
				}
				if err := req.Reply(true, nil); err != nil {
					return
				}
				if req.Type == "exec" {
					go ssh.DiscardRequests(reqs)
					execBuiltin(b, ch, request.Value)
					return
				}
				childCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				go func() { ssh.DiscardRequests(reqs); cancel() }()
				log.Printf("设备 %s 请求子系统 %s", user, request.Value)
				sendStatus(ch, runService(childCtx, conn, ch, service))
				return
			default:
				_ = req.Reply(false, nil)
			}
		}
	}
}

func handleGlobalRequests(reqs <-chan *ssh.Request) {
	for req := range reqs {
		if req.Type == wire.KeepaliveRequest {
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			continue
		}
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
	}
}

func keepaliveLoop(ctx context.Context, conn *ssh.ServerConn) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			done := make(chan error, 1)
			go func() {
				_, _, err := conn.SendRequest(wire.KeepaliveRequest, true, nil)
				done <- err
			}()
			timer := time.NewTimer(45 * time.Second)
			select {
			case err := <-done:
				timer.Stop()
				if err != nil {
					_ = conn.Close()
					return
				}
			case <-timer.C:
				_ = conn.Close()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			}
		}
	}
}

func writeError(w io.Writer, err error) int {
	fmt.Fprintln(w, err)
	return 1
}
