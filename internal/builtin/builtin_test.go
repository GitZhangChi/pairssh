package builtin

import (
	"bytes"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GitZhangChi/pairssh/internal/wire"
)

func openSession(t *testing.T, dir string) *Session {
	t.Helper()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, s *Session, cmd, want string) {
	t.Helper()
	out, msg, code := s.Run(cmd)
	if code != 0 || len(msg) != 0 || string(out) != want {
		t.Errorf("%.64q returned %d, stdout %d bytes (want %d), stderr %q", cmd, code, len(out), len(want), msg)
	}
}

func reject(t *testing.T, s *Session, cmd string, status int) {
	t.Helper()
	out, msg, code := s.Run(cmd)
	if code != status || len(out) != 0 || len(msg) == 0 || !wire.SafeLine(strings.TrimSuffix(string(msg), "\n")) {
		t.Errorf("%.64q returned %d (want %d), stdout %d bytes, stderr %q", cmd, code, status, len(out), msg)
	}
}

func TestSession(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "共享 资料")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, root, "top.txt", "root")
	write(t, dir, "John's file", "中文\t文本\r\n第二行\n末尾无换行")
	write(t, dir, "empty", "")
	s, other := openSession(t, root), openSession(t, root)
	check(t, s, "pwd", "/\n")
	check(t, s, "ls", "top.txt\n共享 资料\n")
	check(t, s, "cd 共享 资料", "")
	check(t, s, "pwd", "/共享 资料\n")
	check(t, other, "pwd", "/\n")
	check(t, s, "ls .", "John's file\nempty\n")
	check(t, s, "cat John's file", "中文\t文本\r\n第二行\n末尾无换行")
	check(t, s, "cat 'empty'", "")
	check(t, s, "cat ../top.txt", "root")
	check(t, s, "ls /top.txt", "top.txt\n")
	check(t, s, `cat "/共享 资料/John's file"`, "中文\t文本\r\n第二行\n末尾无换行")
	reject(t, s, "cd empty", 1)
	reject(t, s, "cd missing", 1)
	reject(t, s, "cat /", 1)
	reject(t, s, "cd ../../", 2)
	check(t, s, "pwd", "/共享 资料\n")
	check(t, s, "cd ..", "")
	check(t, s, "cd '共享 资料'", "")
	check(t, s, "cd /", "")
	check(t, s, "pwd", "/\n")
	check(t, s, "  echo ' 中文 文本 '  ", " 中文 文本 \n")
	check(t, s, "echo -n", "-n\n")
	check(t, s, "echo", "\n")
}

func TestIdentity(t *testing.T) {
	s := openSession(t, t.TempDir())
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	check(t, s, "hostname", host+"\n")
	check(t, s, "whoami", u.Username+"\n")
}

func TestInput(t *testing.T) {
	s := openSession(t, t.TempDir())
	check(t, s, "ls", "")
	for _, cmd := range []string{
		"", " ", "exit", "help", "sh", "cmd.exe", "rm x", "pwd .", "hostname arg", "whoami 1",
		"cd", "cat", "ls ''", "cat \"\"", "ls -a", "cat ' -x'", "ls *", "cat ?",
		"cat ../file", "cd /../dir", "cd x/../../x", "ls //server/share", `cat ..\file`,
		`ls \\server\share`, `cat \\.\CON`, `cat C:\foo`, "ls D:", "cat a:b",
		"cat aux", "cd sub/PRN.txt", "cat Nul .txt", "ls /con", "cat com0", "cat lpt³.ini", "cd .. ./file",
		"echo x\t", "echo x\n", "echo x\r", "echo \u2028", "echo \u202e", "ls \x00", "echo \xff",
		"echo hi; pwd", "cat x | ls", "echo hi && cmd", "echo >file", "echo <file", "echo $(pwd)",
		"echo `pwd`", `cat "a" "b"`, "echo \x1b[31m",
	} {
		reject(t, s, cmd, 2)
	}
	text := strings.Repeat("x", maxLine-len("echo 中")) + "中"
	check(t, s, "echo "+text, text+"\n")
	reject(t, s, "echo "+text+"x", 2)
	check(t, s, "pwd", "/\n")
}

func TestTextOnly(t *testing.T) {
	root := t.TempDir()
	s := openSession(t, root)
	for _, text := range []string{"x\x00y", "x\xff", "x\x1b[0m", "x\ry", "x\r", "x\u009b", "x\u202e"} {
		write(t, root, "data", text)
		reject(t, s, "cat data", 1)
	}
	data := bytes.Repeat([]byte("x"), maxOutput)
	if err := os.WriteFile(filepath.Join(root, "data"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if out, msg, code := s.Run("cat data"); code != 0 || len(msg) != 0 || !bytes.Equal(out, data) {
		t.Fatalf("exactly 8 MiB returned %d, %d bytes, %q", code, len(out), msg)
	}
	if err := os.Truncate(filepath.Join(root, "data"), maxOutput+1); err != nil {
		t.Fatal(err)
	}
	reject(t, s, "cat data", 1)
}

func TestSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "share")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, parent, "private", "outside")
	s := openSession(t, root)
	for name, target := range map[string]string{"absolute": parent, "relative": "..", "file": filepath.Join("..", "private")} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	for _, cmd := range []string{"cat absolute/private", "cat relative/private", "cat file", "cd absolute", "ls relative"} {
		reject(t, s, cmd, 1)
	}
	check(t, s, "pwd", "/\n")

	// Entering a directory must not grant access if it is later redirected.
	cwd := filepath.Join(root, "working")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	check(t, s, "cd working", "")
	if err := os.Rename(cwd, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parent, cwd); err != nil {
		t.Fatal(err)
	}
	reject(t, s, "cat private", 1)
	reject(t, s, "ls", 1)
	check(t, s, "cd /", "")
}

func TestRootAndClose(t *testing.T) {
	root := t.TempDir()
	write(t, root, "file", "")
	for _, name := range []string{"", filepath.Join(root, "missing"), filepath.Join(root, "file")} {
		if s, err := New(name); err == nil {
			s.Close()
			t.Error("accepted invalid root")
		}
	}
	s := openSession(t, root)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reject(t, s, "pwd", 1)
	reject(t, s, "ls", 1)
}
