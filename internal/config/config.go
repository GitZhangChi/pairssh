// Package config binds peer identities to destinations and allowed sources.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/GitZhangChi/pairssh/internal/identity"
	"golang.org/x/crypto/ssh"
)

type Keys struct {
	Host   string `json:"host_key,omitempty"`
	Client string `json:"client_key,omitempty"`
}

type Peer struct {
	Address           string   `json:"address,omitempty"`
	FallbackAddresses []string `json:"fallback_addresses,omitempty"`
	Sources           []string `json:"sources,omitempty"`
	Shell             bool     `json:"shell,omitempty"`
	Keys
}

type ShellConfig struct {
	Program string   `json:"program,omitempty"`
	Args    []string `json:"args,omitempty"`
	Exec    []string `json:"exec,omitempty"`
}

type Service struct {
	Program string   `json:"program"`
	Args    []string `json:"args"`
	After   []string `json:"after,omitempty"`
	Allow   []string `json:"allow"`
	Script  string   `json:"script"`
	SHA256  string   `json:"sha256"`
}

type Config struct {
	Name     string             `json:"name"`
	Address  string             `json:"address,omitempty"` // Legacy LAN listener and outgoing bind address.
	Listen   string             `json:"listen,omitempty"`
	Share    string             `json:"share,omitempty"`
	Shell    *ShellConfig       `json:"shell,omitempty"`
	Peers    map[string]Peer    `json:"peers"`
	Services map[string]Service `json:"services,omitempty"`
	Dir      string             `json:"-"`
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func Directory() string {
	if p := os.Getenv("PAIRSSH_DIR"); p != "" {
		return p
	}
	if p := os.Getenv("HSSH_DIR"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".config", "pairssh")
	// Never silently switch identities when the new directory is inaccessible.
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		legacy := filepath.Join(home, ".config", "hssh")
		if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
			return legacy
		}
	}
	return dir
}

func checkDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("配置目录必须使用绝对路径")
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("配置目录无效")
	}
	return nil
}

// Init creates missing keys only. Re-running it exports just the public part.
func Init(dir string) (Keys, error) {
	if !filepath.IsAbs(dir) {
		return Keys{}, errors.New("无效的配置目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Keys{}, err
	}
	if err := checkDir(dir); err != nil {
		return Keys{}, err
	}
	ensure := func(name string) (string, error) {
		p := filepath.Join(dir, name)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return identity.Generate(p)
		}
		s, err := identity.Load(p)
		if err != nil {
			return "", err
		}
		return identity.Public(s), nil
	}
	host, err := ensure("host.pem")
	if err != nil {
		return Keys{}, err
	}
	client, err := ensure("client.pem")
	if err != nil {
		return Keys{}, err
	}
	if host == client {
		return Keys{}, errors.New("两种身份必须使用独立密钥")
	}
	return Keys{Host: host, Client: client}, nil
}

func Load(dir string) (*Config, error) {
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "config.json")
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 128<<10 {
		return nil, errors.New("配置文件无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var cfg Config
	dec := json.NewDecoder(io.LimitReader(f, 128<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("配置文件末尾有多余内容")
	}
	cfg.Dir = dir
	return &cfg, cfg.Validate()
}

func (c *Config) Validate() error {
	if !validName.MatchString(c.Name) || len(c.Peers) == 0 {
		return errors.New("请设置有效的设备名和至少一个对端")
	}
	listen, err := c.validateListener()
	if err != nil {
		return err
	}
	hasInbound := false
	keys := map[string]bool{}
	for name, p := range c.Peers {
		if !validName.MatchString(name) || name == c.Name {
			return fmt.Errorf("无效对端 %q", name)
		}
		if err := c.validatePeer(p, listen); err != nil {
			return fmt.Errorf("对端 %q: %w", name, err)
		}
		hasInbound = hasInbound || p.Client != ""
		for _, line := range []string{p.Host, p.Client} {
			if line == "" {
				continue
			}
			k, err := identity.ParsePublic(line)
			if err != nil {
				return fmt.Errorf("对端 %q: %w", name, err)
			}
			id := string(k.Marshal())
			if keys[id] {
				return errors.New("对端身份密钥重复")
			}
			keys[id] = true
		}
	}
	if listen.IsValid() && !hasInbound {
		return errors.New("监听时至少要授权一个入站对端")
	}
	if c.Shell != nil {
		if !listen.IsValid() {
			return errors.New("设置 shell 时必须指定 listen")
		}
		if c.Shell.Program != "" && (!filepath.IsAbs(c.Shell.Program) || strings.ContainsRune(c.Shell.Program, 0)) {
			return errors.New("shell.program 必须使用绝对路径且不含空字符")
		}
		for _, arg := range append(append([]string{}, c.Shell.Args...), c.Shell.Exec...) {
			if strings.ContainsRune(arg, 0) {
				return errors.New("shell 参数无效")
			}
		}
	}
	for name, s := range c.Services {
		if !validName.MatchString(name) || !filepath.IsAbs(s.Program) || !filepath.IsAbs(s.Script) || !digest.MatchString(s.SHA256) || len(s.Allow) == 0 {
			return fmt.Errorf("未明确配置子系统 %q 的路径、校验值或授权", name)
		}
		for _, who := range s.Allow {
			if c.Peers[who].Client == "" {
				return fmt.Errorf("子系统 %q 列出的设备 %q 缺少入站权限", name, who)
			}
		}
		for _, arg := range append(append([]string{}, s.Args...), s.After...) {
			if strings.ContainsRune(arg, 0) {
				return errors.New("子系统参数无效")
			}
		}
	}
	return nil
}

func (c *Config) Signer(host bool) (ssh.Signer, error) {
	name := "client.pem"
	if host {
		name = "host.pem"
	}
	return identity.Load(filepath.Join(c.Dir, name))
}
