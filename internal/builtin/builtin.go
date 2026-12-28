// Package builtin runs a fixed set of read-only commands without a shell.
package builtin

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/user"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/GitZhangChi/pairssh/internal/wire"
)

const (
	maxLine   = wire.MaxCommandBytes
	maxOutput = 8 << 20
)

// Session holds a virtual working directory relative to the shared root.
type Session struct {
	mu   sync.Mutex
	root *os.Root
	cwd  string
}

// New opens an explicitly selected shared directory.
func New(root string) (*Session, error) {
	// Opening a misconfigured root that points at a FIFO can block indefinitely.
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, errors.New("请指定可访问的共享目录")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.New("无法打开共享目录")
	}
	return &Session{root: r, cwd: "."}, nil
}

func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return nil
	}
	err := s.root.Close()
	s.root = nil
	return err
}

// Run accepts one command with at most one literal argument. Status 2 indicates
// invalid input, status 1 a failed operation. Errors never include host paths.
func (s *Session) Run(line string) (stdout, stderr []byte, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return failure(1, "会话已关闭")
	}
	if len(line) > maxLine || !safeLine(line) {
		return failure(2, "请输入一行不含控制字符的 UTF-8 文本，最多 4096 字节")
	}
	cmd, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
	arg = strings.TrimSpace(arg)
	switch cmd {
	case "hostname", "whoami", "pwd":
		if arg != "" {
			return failure(2, cmd+" 不接受参数")
		}
		if cmd == "pwd" {
			return []byte(path.Join("/", s.cwd) + "\n"), nil, 0
		}
		return identity(cmd)
	case "ls", "cd", "cat", "echo":
	default:
		return failure(2, "支持 hostname、whoami、pwd、cd、ls、cat 和 echo")
	}

	if len(arg) >= 2 && (arg[0] == '"' || arg[0] == '\'') && arg[0] == arg[len(arg)-1] {
		arg = arg[1 : len(arg)-1]
		if arg == "" && cmd != "echo" {
			return failure(2, "路径不能为空")
		}
	}
	if strings.ContainsAny(arg, "\";&|<>$`") {
		return failure(2, "不支持命令分隔符、重定向符或变量表达式")
	}
	if cmd == "echo" {
		return []byte(arg + "\n"), nil, 0
	}
	if arg == "" && cmd != "ls" {
		return failure(2, cmd+" 需要一个路径")
	}
	name, ok := s.resolve(arg)
	if !ok {
		return failure(2, "请使用共享目录内的路径，以 / 分隔，不支持选项或通配符")
	}
	return s.fileCommand(cmd, name)
}

func failure(status int, msg string) ([]byte, []byte, int) {
	return nil, []byte(msg + "\n"), status
}

func identity(cmd string) ([]byte, []byte, int) {
	var value string
	var err error
	switch cmd {
	case "hostname":
		value, err = os.Hostname()
	case "whoami":
		var u *user.User
		u, err = user.Current()
		if err == nil {
			value = u.Username
		}
	}
	if err != nil || value == "" || len(value) >= maxOutput || !safeLine(value) {
		return failure(1, cmd+" 无法读取")
	}
	return []byte(value + "\n"), nil, 0
}

// Clean a relative path, so that an attempt to go above "/" remains visible.
// os.Root enforces the filesystem boundary even if a symlink changes later.
func (s *Session) resolve(arg string) (string, bool) {
	if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "//") ||
		strings.TrimSpace(arg) != arg || strings.ContainsAny(arg, "\\:*?") {
		return "", false
	}
	for part := range strings.SplitSeq(arg, "/") {
		if part == "." || part == ".." {
			continue
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || reserved(part) {
			return "", false
		}
	}
	base := s.cwd
	if strings.HasPrefix(arg, "/") {
		base, arg = ".", arg[1:]
	}
	name := path.Join(base, arg)
	return name, len(name) <= maxLine && name != ".." && !strings.HasPrefix(name, "../")
}

// Reject DOS device names consistently, including extensions and superscript digits.
func reserved(part string) bool {
	base, _, _ := strings.Cut(part, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "NUL", "CON", "PRN", "AUX":
		return true
	}
	return (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) &&
		utf8.RuneCountInString(base[3:]) == 1 && strings.Contains("0123456789¹²³", base[3:])
}

func (s *Session) fileCommand(cmd, name string) ([]byte, []byte, int) {
	info, err := s.root.Stat(name)
	if err != nil {
		return failure(1, cmd+" 无法访问该路径")
	}
	switch cmd {
	case "cd":
		if !info.IsDir() {
			return failure(1, "cd 需要目录")
		}
		s.cwd = name
		return nil, nil, 0
	case "ls":
		if info.Mode().IsRegular() {
			return []byte(path.Base(name) + "\n"), nil, 0
		}
		if !info.IsDir() {
			return failure(1, "ls 仅支持目录或普通文件")
		}
	case "cat":
		if !info.Mode().IsRegular() {
			return failure(1, "cat 仅支持普通文件")
		}
	}

	// A FIFO swapped in after Stat must not block OpenFile. Check the actual
	// handle before attempting a read, even if the first Stat was successful.
	flags := os.O_RDONLY
	if runtime.GOOS != "windows" {
		flags |= syscall.O_NONBLOCK
	}
	f, err := s.root.OpenFile(name, flags, 0)
	if err != nil {
		return failure(1, cmd+" 无法打开该路径")
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || (cmd == "ls" && !info.IsDir()) || (cmd == "cat" && !info.Mode().IsRegular()) {
		return failure(1, cmd+" 无法确认文件类型")
	}
	if cmd == "ls" {
		return list(f)
	}
	if info.Size() > maxOutput {
		return failure(1, "文件超过 8 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxOutput+1))
	if err != nil || len(data) > maxOutput {
		return failure(1, "文件读取失败或超过 8 MiB")
	}
	if !safeText(data) {
		return failure(1, "cat 仅支持 UTF-8 文本")
	}
	return data, nil, 0
}

func list(dir *os.File) ([]byte, []byte, int) {
	var names []string
	size := 0
	for {
		batch, err := dir.Readdirnames(128)
		for _, name := range batch {
			size += len(name) + 1
			if size > maxOutput || !safeLine(name) {
				return failure(1, "目录列表超过 8 MiB 或含有无效文件名")
			}
			names = append(names, name)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return failure(1, "无法读取目录")
		}
	}
	slices.Sort(names)
	var out bytes.Buffer
	out.Grow(size)
	for _, name := range names {
		out.WriteString(name)
		out.WriteByte('\n')
	}
	return out.Bytes(), nil, 0
}

func unsafeRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r)
}

func safeLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unsafeRune)
}

func safeText(data []byte) bool {
	for len(data) > 0 {
		r, n := utf8.DecodeRune(data)
		data = data[n:]
		switch r {
		case '\n', '\t':
			continue
		case '\r':
			if len(data) == 0 || data[0] != '\n' {
				return false
			}
		default:
			if (r == utf8.RuneError && n == 1) || unsafeRune(r) {
				return false
			}
		}
	}
	return true
}
