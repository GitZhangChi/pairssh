// Package identity manages independent Ed25519 keys for SSH clients and hosts.
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Bound both inputs before decoding. This is well above either key encoding.
const maxKeySize = 4096

// Generate exclusively creates one PKCS#8 PEM file in an existing private
// directory. On Windows the file inherits the directory's ACL.
func Generate(path string) (string, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err := privateFileInfo(f); err != nil {
		f.Close()
		return "", err
	}
	_, writeErr := f.Write(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return "", err
	}
	return Public(signer), nil
}

func privateFileInfo(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("私钥必须是普通文件")
	}
	if runtime.GOOS != "windows" && info.Mode()&^0600 != 0 {
		return nil, fmt.Errorf("私钥权限 %s 过宽，请设置为 0600 或 0400", info.Mode())
	}
	return info, nil
}

// Load accepts a single unencrypted Ed25519 PKCS#8 private key.
func Load(path string) (ssh.Signer, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("私钥必须是普通文件，不能使用符号链接")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|readFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Check the actual open file before reading, even if the path changed.
	info, err := privateFileInfo(f)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, info) {
		return nil, errors.New("私钥文件在打开时发生变化")
	}

	data, err := io.ReadAll(io.LimitReader(f, maxKeySize+1))
	if err != nil {
		return nil, err
	}
	invalid := errors.New("需要单个未加密的 Ed25519 PKCS#8 PEM 私钥")
	if len(data) > maxKeySize {
		return nil, invalid
	}
	data = bytes.TrimSpace(data)
	// pem.Decode skips arbitrary text and malformed blocks before a valid key.
	if !bytes.HasPrefix(data, []byte("-----BEGIN PRIVATE KEY-----")) || bytes.Count(data, []byte("-----BEGIN")) != 1 {
		return nil, invalid
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 || len(rest) != 0 {
		return nil, invalid
	}
	raw, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := raw.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, invalid
	}
	return ssh.NewSignerFromKey(key)
}

// Public formats the signer's public key without a comment or trailing newline.
func Public(s ssh.Signer) string {
	return strings.TrimSuffix(string(ssh.MarshalAuthorizedKey(s.PublicKey())), "\n")
}

// ParsePublic accepts only one canonical Ed25519 line, optionally ending in LF
// or CRLF. Never silently discard authorized_keys options or additional keys.
func ParsePublic(line string) (ssh.PublicKey, error) {
	invalid := errors.New("需要一行不带选项或注释的 ssh-ed25519 公钥")
	if len(line) > maxKeySize || !strings.HasPrefix(line, ssh.KeyAlgoED25519+" ") {
		return nil, invalid
	}
	if trimmed, ok := strings.CutSuffix(line, "\n"); ok {
		line = strings.TrimSuffix(trimmed, "\r")
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || key.Type() != ssh.KeyAlgoED25519 || line+"\n" != string(ssh.MarshalAuthorizedKey(key)) {
		return nil, invalid
	}
	return key, nil
}
