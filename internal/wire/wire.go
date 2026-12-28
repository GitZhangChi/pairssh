// Package wire declares the SSH application profile shared by the two ends.
package wire

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

// Version 3 accepts one built-in in the channel-open payload. Only use this
// optimization when the authenticated peer advertises this exact profile.
const Version = "SSH-2.0-PairSSH_3"
const ExecChannel = "exec-v1@gitzhangchi.github.io"
const ShellExecRequest = "shell-exec@gitzhangchi.github.io"
const KeepaliveRequest = "keepalive@gitzhangchi.github.io"

// MaxCommandBytes excludes the SSH string length prefix.
const MaxCommandBytes = 4096
const MaxShellCommandBytes = 64 << 10
const MaxOutputBytes = 8 << 20

func UnsafeRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
}

func SafeLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, UnsafeRune)
}

type Request struct{ Value string }
type Exit struct{ Status uint32 }

type PtyReq struct {
	Term     string
	Columns  uint32
	Rows     uint32
	WidthPx  uint32
	HeightPx uint32
	Modes    string
}

type WindowChange struct {
	Columns  uint32
	Rows     uint32
	WidthPx  uint32
	HeightPx uint32
}

type EnvReq struct {
	Name  string
	Value string
}

func Algorithms() ssh.Config {
	a := ssh.SupportedAlgorithms()
	return ssh.Config{KeyExchanges: a.KeyExchanges, Ciphers: a.Ciphers, MACs: a.MACs}
}
