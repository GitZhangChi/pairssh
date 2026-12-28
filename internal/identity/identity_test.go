package identity

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestIndependentKeys(t *testing.T) {
	dir := t.TempDir()
	var previous ssh.PublicKey
	for _, name := range []string{"host", "client"} {
		path := filepath.Join(dir, name)
		line, err := Generate(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(line, "ssh-ed25519 ") || len(strings.Fields(line)) != 2 || strings.TrimSpace(line) != line {
			t.Fatal("expected a single Ed25519 public key with no comment or newline")
		}
		signer, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if Public(signer) != line {
			t.Fatal("generated and reloaded public keys differ")
		}
		message := []byte("test")
		sig, err := signer.Sign(rand.Reader, message)
		if err != nil {
			t.Fatal(err)
		}
		if previous != nil && previous.Verify(message, sig) == nil {
			t.Fatal("host verified client signature")
		}
		for _, suffix := range []string{"", "\n", "\r\n"} {
			key, err := ParsePublic(line + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if err := key.Verify(message, sig); err != nil {
				t.Fatal(err)
			}
			previous = key
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected only two private files, found %d (%v)", len(files), err)
	}
}

func TestNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "existing")
	if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if line, err := Generate(path); !errors.Is(err, os.ErrExist) || line != "" {
		t.Fatalf("expected exclusive create error, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unchanged" {
		t.Fatalf("existing file changed (%v)", err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("accepted a directory")
	}
}

func TestRejectSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if _, err := Generate(link); err == nil {
		t.Fatal("created a file through a dangling symlink")
	}
	if _, err := Generate(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(link); err == nil {
		t.Fatal("followed a symlink")
	}
}

func TestPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses inherited ACLs")
	}
	path := filepath.Join(t.TempDir(), "key")
	if _, err := Generate(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&^0600 != 0 {
		t.Fatalf("insecure generated file (%v)", err)
	}
	for _, mode := range []os.FileMode{0400, 0640, 0604, 0700} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); (err == nil) != (mode == 0400) {
			t.Fatalf("unexpected result with %04o: %v", mode, err)
		}
	}
}

func TestRejectMalformedKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	line, err := Generate(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	nonEd25519, err := ssh.NewSignerFromKey(other)
	if err != nil {
		t.Fatal(err)
	}
	for i, invalid := range []string{
		"", "ssh-ed25519 invalid", line + " comment", "restrict " + line, line + "\n" + line,
		"# ignored\n" + line, line + "\r", strings.Replace(line, "ssh-ed25519", "ssh-rsa", 1), Public(nonEd25519),
	} {
		if key, err := ParsePublic(invalid); err == nil || key != nil {
			t.Errorf("accepted invalid public key case %d", i)
		}
	}
	for i, invalid := range [][]byte{
		nil, []byte(line), data[:len(data)/2], bytes.Repeat(data, 2), append([]byte("junk\n"), data...),
		[]byte(string(data) + "extra"), append(bytes.Repeat([]byte(" "), maxKeySize), data...),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
	} {
		if err := os.WriteFile(path, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if signer, err := Load(path); err == nil || signer != nil {
			t.Errorf("accepted invalid private key case %d", i)
		}
	}
}
