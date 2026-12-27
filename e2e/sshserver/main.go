// Throwaway local SSH/SFTP test server for Haven E2E tests.
// Serves an isolated POSIX-like SFTP root (mapped onto a local directory) and a small fake shell.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var (
	rootDir string
)

func main() {
	addr := flag.String("addr", "127.0.0.1:2222", "listen address")
	root := flag.String("root", ".", "SFTP root directory")
	user := flag.String("user", "test", "SSH username")
	pass := flag.String("pass", "testpass", "SSH password")
	flag.Parse()
	rootDir = *root
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		log.Fatal(err)
	}
	// initial files for the SFTP test
	seedFiles()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		log.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if c.User() == *user && string(password) == *pass {
				return nil, nil
			}
			return nil, errors.New("invalid credentials")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("fake ssh server listening on %s (root=%s user=%s)", ln.Addr(), rootDir, *user)
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept: %v", err)
			continue
		}
		go handleConn(conn, cfg)
	}
}

func seedFiles() {
	_ = os.WriteFile(filepath.Join(rootDir, "hello.txt"), []byte("hello from fake sftp\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(rootDir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(rootDir, "docs", "readme.md"), []byte("# fake sftp docs\n"), 0o644)
}

func handleConn(c net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		_ = c.Close()
		return
	}
	defer sconn.Close()
	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}()
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		ch, chReqs, err := newChan.Accept()
		if err != nil {
			continue
		}
		go handleSession(ch, chReqs)
	}
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		_ = ch.Close()
	}()
	for req := range reqs {
		switch req.Type {
		case "pty-req", "env":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "window-change":
			// no reply expected
		case "shell":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				serveShell(ch)
			}()
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				serveExec(ch, payload.Command)
			}()
		case "subsystem":
			var payload struct{ Name string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			if payload.Name != "sftp" {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				server := sftp.NewRequestServer(ch, newSFTPHandlers(rootDir), sftp.WithStartDirectory("/"))
				if err := server.Serve(); err != nil && !errors.Is(err, io.EOF) {
					log.Printf("sftp serve: %v", err)
				}
				_ = server.Close()
			}()
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

/* ------------------------------- fake shell ------------------------------- */

func serveShell(ch ssh.Channel) {
	cwd := "/"
	fmt.Fprint(ch, "Welcome to fake-haven-ssh (test server)\r\n")
	prompt := func() {
		fmt.Fprintf(ch, "test@haven-test-ssh:%s$ ", cwd)
	}
	prompt()
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := ch.Read(buf)
		if err != nil || n == 0 {
			return
		}
		b := buf[0]
		switch b {
		case '\r', '\n':
			_, _ = ch.Write([]byte("\r\n"))
			cmd := strings.TrimSpace(string(line))
			line = line[:0]
			if cmd == "" {
				prompt()
				continue
			}
			exit, nextCwd := runShellCommand(ch, cmd, cwd)
			cwd = nextCwd
			if exit {
				return
			}
			prompt()
		case 0x03: // Ctrl+C
			_, _ = ch.Write([]byte("^C\r\n"))
			line = line[:0]
			prompt()
		case 0x04: // Ctrl+D
			_, _ = ch.Write([]byte("\r\nlogout\r\n"))
			return
		case 0x7f, 0x08: // backspace
			if len(line) > 0 {
				line = line[:len(line)-1]
				_, _ = ch.Write([]byte("\b \b"))
			}
		case 0x1b: // escape sequence (arrow keys etc.)
			// consume up to 2 more bytes
			for i := 0; i < 2; i++ {
				if _, err := ch.Read(buf); err != nil {
					return
				}
			}
		default:
			if b >= 0x20 && b < 0x7f {
				line = append(line, b)
				_, _ = ch.Write([]byte{b})
			}
		}
	}
}

func serveExec(ch ssh.Channel, command string) {
	_, _ = ch.Write([]byte(runExecCommand(command)))
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
}

func runExecCommand(command string) string {
	switch strings.TrimSpace(command) {
	case "whoami":
		return "test\n"
	case "pwd":
		return "/\n"
	case "hostname":
		return "haven-test-ssh\n"
	case "uname", "uname -a":
		return "Linux haven-test-ssh 6.1.0-test x86_64 GNU/Linux\n"
	default:
		if strings.HasPrefix(command, "echo ") {
			return strings.TrimPrefix(command, "echo ") + "\n"
		}
		return ""
	}
}

func runShellCommand(ch ssh.Channel, cmd, cwd string) (exit bool, nextCwd string) {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false, cwd
	}
	switch fields[0] {
	case "exit", "logout":
		_, _ = ch.Write([]byte("logout\r\n"))
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		return true, cwd
	case "whoami":
		_, _ = ch.Write([]byte("test\r\n"))
	case "hostname":
		_, _ = ch.Write([]byte("haven-test-ssh\r\n"))
	case "pwd":
		_, _ = ch.Write([]byte(cwd + "\r\n"))
	case "uname":
		_, _ = ch.Write([]byte("Linux haven-test-ssh 6.1.0-test x86_64 GNU/Linux\r\n"))
	case "id":
		_, _ = ch.Write([]byte("uid=1000(test) gid=1000(test) groups=1000(test)\r\n"))
	case "echo":
		_, _ = ch.Write([]byte(strings.Join(fields[1:], " ") + "\r\n"))
	case "clear":
		_, _ = ch.Write([]byte("\x1b[2J\x1b[H"))
	case "cd":
		target := "/"
		if len(fields) > 1 {
			target = fields[1]
		}
		cp := cleanVirtual(path.Join(cwd, target))
		if st, err := os.Stat(mapPath(cp)); err == nil && st.IsDir() {
			nextCwd = cp
		} else {
			_, _ = ch.Write([]byte("cd: " + target + ": No such file or directory\r\n"))
		}
	case "ls":
		target := "."
		if len(fields) > 1 {
			target = fields[1]
		} else if len(fields) > 2 {
			target = fields[1]
		}
		vp := cleanVirtual(path.Join(cwd, target))
		entries, err := os.ReadDir(mapPath(vp))
		if err != nil {
			_, _ = ch.Write([]byte("ls: cannot access '" + target + "': No such file or directory\r\n"))
		} else {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			sort.Strings(names)
			_, _ = ch.Write([]byte(strings.Join(names, "  ") + "\r\n"))
		}
	case "cat":
		if len(fields) < 2 {
			_, _ = ch.Write([]byte("cat: missing file operand\r\n"))
			return false, cwd
		}
		data, err := os.ReadFile(mapPath(cleanVirtual(path.Join(cwd, fields[1]))))
		if err != nil {
			_, _ = ch.Write([]byte("cat: " + fields[1] + ": No such file or directory\r\n"))
		} else {
			_, _ = ch.Write([]byte(strings.ReplaceAll(string(data), "\n", "\r\n")))
		}
	default:
		_, _ = ch.Write([]byte("sh: " + fields[0] + ": not found\r\n"))
	}
	return false, cwd
}

/* ------------------------------- virtual SFTP ------------------------------ */

func cleanVirtual(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	c := path.Clean(p)
	if c == "." || c == "" {
		return "/"
	}
	return c
}

func mapPath(vp string) string {
	vp = cleanVirtual(vp)
	rel := strings.TrimPrefix(vp, "/")
	return filepath.Join(rootDir, filepath.FromSlash(rel))
}

type listerat []os.FileInfo

func (f listerat) ListAt(ls []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(f)) {
		return 0, io.EOF
	}
	n := copy(ls, f[offset:])
	if n < len(ls) {
		return n, io.EOF
	}
	return n, nil
}

type sftpFS struct {
	root string
}

func newSFTPHandlers(root string) sftp.Handlers {
	fs := &sftpFS{root: root}
	return sftp.Handlers{FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs}
}

func (fs *sftpFS) path(vp string) string {
	return filepath.Join(fs.root, filepath.FromSlash(strings.TrimPrefix(cleanVirtual(vp), "/")))
}

func openFlags(r *sftp.Request) int {
	p := r.Pflags()
	flags := os.O_RDONLY
	if p.Write {
		flags = os.O_RDWR
	}
	if p.Creat {
		flags |= os.O_CREATE
	}
	if p.Trunc {
		flags |= os.O_TRUNC
	}
	if p.Excl {
		flags |= os.O_EXCL
	}
	return flags
}

func (fs *sftpFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	f, err := os.OpenFile(fs.path(r.Filepath), openFlags(r), 0o644)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (fs *sftpFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	f, err := os.OpenFile(fs.path(r.Filepath), openFlags(r), 0o644)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (fs *sftpFS) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	f, err := os.OpenFile(fs.path(r.Filepath), openFlags(r), 0o644)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (fs *sftpFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	p := fs.path(r.Filepath)
	switch r.Method {
	case "List":
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue
			}
			infos = append(infos, vfileInfo{info, e.Name()})
		}
		return listerat(infos), nil
	case "Stat":
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		return listerat{vfileInfo{info, path.Base(cleanVirtual(r.Filepath))}}, nil
	}
	return nil, errors.New("unsupported list method")
}

func (fs *sftpFS) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	p := fs.path(r.Filepath)
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	return listerat{vfileInfo{info, path.Base(cleanVirtual(r.Filepath))}}, nil
}

func (fs *sftpFS) Readlink(p string) (string, error) {
	return os.Readlink(fs.path(p))
}

func (fs *sftpFS) RealPath(p string) (string, error) {
	return cleanVirtual(p), nil
}

func (fs *sftpFS) Filecmd(r *sftp.Request) error {
	p := fs.path(r.Filepath)
	switch r.Method {
	case "Setstat":
		attrs := r.Attributes()
		flags := r.AttrFlags()
		if flags.Permissions {
			_ = os.Chmod(p, attrs.FileMode().Perm())
		}
		if flags.Size {
			if err := os.Truncate(p, int64(attrs.Size)); err != nil {
				return err
			}
		}
		if flags.Acmodtime {
			_ = os.Chtimes(p, attrs.AccessTime(), attrs.ModTime())
		}
		return nil
	case "Rename":
		target := fs.path(r.Target)
		if _, err := os.Lstat(target); err == nil {
			return os.ErrExist
		}
		return os.Rename(p, target)
	case "PosixRename":
		target := fs.path(r.Target)
		if p == target {
			return nil
		}
		// Windows os.Rename doesn't overwrite; emulate POSIX rename.
		if st, err := os.Lstat(target); err == nil {
			if st.IsDir() {
				if err := os.Remove(target); err != nil {
					return err
				}
			} else {
				if err := os.Remove(target); err != nil {
					return err
				}
			}
		}
		return os.Rename(p, target)
	case "Rmdir", "Remove":
		return os.Remove(p)
	case "Mkdir":
		return os.Mkdir(p, 0o755)
	case "Symlink":
		return os.Symlink(fs.path(r.Filepath), fs.path(r.Target))
	case "Link":
		return os.Link(p, fs.path(r.Target))
	}
	return fmt.Errorf("unsupported cmd %s", r.Method)
}

func (fs *sftpFS) PosixRename(r *sftp.Request) error {
	return fs.Filecmd(&sftp.Request{Method: "PosixRename", Filepath: r.Filepath, Target: r.Target})
}

func (fs *sftpFS) StatVFS(r *sftp.Request) (*sftp.StatVFS, error) {
	return &sftp.StatVFS{}, nil
}

// vfileInfo keeps the virtual base name for entries (on Windows filepath names are fine anyway).
type vfileInfo struct {
	os.FileInfo
	name string
}

func (v vfileInfo) Name() string { return v.name }
