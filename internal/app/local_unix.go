//go:build darwin || linux

package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

type endpoint struct {
	Socket             uint64
	PID                int
	UID                int
	Dir, Version, Mode string
	Key                []byte
}

func privateDir(dir string, create bool) (string, error) {
	if create && os.MkdirAll(dir, 0700) != nil {
		return "", errIdentity
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", errIdentity
	}
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return "", errOffline
	}
	if err != nil || !info.IsDir() || !private(info) {
		return "", errIdentity
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errIdentity
	}
	if len(dir)+len("/rp.sock") >= 104 {
		return "", errors.New("use a shorter private state path for Unix sockets")
	}
	return dir, nil
}
func private(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid() && fi.Mode().Perm()&0077 == 0
}

// Separate the short launch critical section from lifetime ownership.
func tryLock(dir, name string, create bool) (*os.File, error) {
	flags := os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(filepath.Join(dir, name), flags, 0600)
	if !create && os.IsNotExist(err) {
		return nil, errOffline
	}
	if err != nil {
		return nil, errIdentity
	}
	info, err := f.Stat()
	if err != nil || !private(info) || !info.Mode().IsRegular() {
		f.Close()
		return nil, errIdentity
	}
	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, errIdentity
	}
	return f, nil
}

const (
	checkHealth byte = iota
	withSkill
	withoutSkill
)

func (e endpoint) proof(nonce []byte, role string, o localOptions) []byte {
	mac := hmac.New(sha256.New, e.Key)
	mac.Write(nonce)
	fmt.Fprintf(mac, "%s|%d|%d|%q|%s|%s", role, e.PID, os.Geteuid(), e.Dir, version, e.Mode)
	if nonce[0] != checkHealth {
		fmt.Fprintf(mac, "|%t|%t|%q|%q", o.manage, o.interactive, o.writeID, o.deleteID)
		env := os.Environ()
		sort.Strings(env)
		for _, v := range env {
			if strings.HasPrefix(v, "REDISPILOT_SECRET_") {
				fmt.Fprintf(mac, "|%q", v)
			}
		}
	}
	return mac.Sum(nil)
}
func exchange(c net.Conn, want []byte) bool {
	var b [sha256.Size]byte
	_, err := io.ReadFull(c, b[:])
	return err == nil && hmac.Equal(want, b[:])
}

func loadEndpoint(dir string, retiring bool) (endpoint, error) {
	path := filepath.Join(dir, "runtime.json")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !private(st) || st.Size() > 4096 {
		return endpoint{}, errIdentity
	}
	b, err := os.ReadFile(path)
	var e endpoint
	if err != nil || json.Unmarshal(b, &e) != nil || len(e.Key) != 32 || e.PID <= 0 || e.UID != os.Geteuid() || e.Dir != dir || (e.Mode != "auto" && e.Mode != "manual") {
		return endpoint{}, errIdentity
	}
	// Only the exclusive owner may retire known, wire-compatible stale
	// records. A live handshake always requires this exact version.
	if e.Version != version {
		if !retiring {
			return endpoint{}, errIdentity
		}
		switch e.Version {
		case "0.3.0", "1.0.0-rc.1", "1.0.0-rc.2", "1.0.0-rc.3", "1.0.0-rc.4",
			"1.0.0-rc.5", "1.0.0-rc.6", "1.0.0-rc.7", "1.0.0-rc.8", "1.0.0-rc.9":
		default:
			return endpoint{}, errIdentity
		}
	}
	return e, nil
}

// Caller holds owner.lock. A matching record is required even after a crash.
func staleSocket(dir string) (bool, error) {
	st, err := os.Lstat(filepath.Join(dir, "rp.sock"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errIdentity
	}
	e, err := loadEndpoint(dir, true)
	if err != nil || !socketMatches(st, e) {
		return false, errIdentity
	}
	return true, nil
}
func socketMatches(st os.FileInfo, e endpoint) bool {
	return st.Mode()&os.ModeSocket != 0 && private(st) && st.Sys().(*syscall.Stat_t).Ino == e.Socket
}
func discover(dir string, o localOptions, op byte) (net.Conn, health, error) {
	bad := health{Mode: "local", Version: version, State: "unverified"}
	lock, err := tryLock(dir, "owner.lock", false)
	if lock != nil {
		_, checkErr := staleSocket(dir)
		lock.Close()
		if checkErr != nil {
			return nil, bad, checkErr
		}
		return nil, bad, errOffline
	}
	if err != nil {
		return nil, bad, err
	}
	e, err := loadEndpoint(dir, false)
	if err != nil {
		return nil, bad, err
	}
	if op != checkHealth && o.manual != (e.Mode == "manual") {
		return nil, bad, errors.New("service mode mismatch; use auto -manual for a manual local service")
	}
	path := filepath.Join(dir, "rp.sock")
	st, err := os.Lstat(path)
	if err != nil || !socketMatches(st, e) {
		return nil, bad, errIdentity
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, bad, errIdentity
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	challenge := make([]byte, 65)
	challenge[0] = op
	rand.Read(challenge[1:33])
	if _, err = c.Write(challenge[:33]); err != nil {
		return nil, bad, errIdentity
	}
	if _, err = io.ReadFull(c, challenge[33:]); err != nil || !exchange(c, e.proof(challenge, "server", o)) {
		return nil, bad, errIdentity
	}
	if _, err = c.Write(e.proof(challenge, "client", o)); err != nil {
		return nil, bad, errIdentity
	}
	if op == checkHealth {
		var h health
		if json.NewDecoder(io.LimitReader(c, 2048)).Decode(&h) != nil {
			return nil, bad, errIdentity
		}
		return nil, h, nil
	}
	var ready [1]byte
	if _, err = io.ReadFull(c, ready[:]); err != nil || ready[0] != 1 {
		return nil, bad, errIdentity
	}
	ok = true
	c.SetDeadline(time.Time{})
	return c, health{}, nil
}
func diagnose(dir string) (health, error) {
	report := health{Mode: "local", Version: version, State: "unverified"}
	path, err := privateDir(dir, false)
	if err == nil {
		_, report, err = discover(path, localOptions{}, checkHealth)
	}
	if errors.Is(err, errOffline) {
		report.State = "offline"
	}
	return report, err
}

func attach(ctx context.Context, dir string, o localOptions) (net.Conn, error) {
	dir, err := privateDir(dir, !o.manual)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		lock, err := tryLock(dir, "launch.lock", true)
		if err != nil {
			return nil, err
		}
		if lock != nil {
			defer lock.Close()
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	op := withSkill
	if o.noSkill {
		op = withoutSkill
	}
	c, _, err := discover(dir, o, op)
	if !errors.Is(err, errOffline) || o.manual {
		return c, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"-dir", dir, "local", "-background", "-idle", o.idle.String(), "-allow-write", o.writeID, "-allow-delete", o.deleteID}
	if o.manage {
		args = append(args, "-manage")
	}
	if o.interactive {
		args = append(args, "-interactive")
	}
	child := exec.Command(exe, args...)
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Dir = dir
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	child.Stdout = writer
	err = child.Start()
	writer.Close()
	if err != nil {
		return nil, err
	}
	go child.Wait()
	deadline, _ := ctx.Deadline()
	reader.SetReadDeadline(deadline)
	var ready [1]byte
	if _, err = io.ReadFull(reader, ready[:]); err != nil || ready[0] != 1 {
		return nil, errors.New("local service could not start; check state permissions or use serve")
	}
	c, _, err = discover(dir, o, op)
	return c, err
}

// Only authenticated MCP sessions hold a lease. Health checks do not renew it.
type lifetime struct {
	sync.Mutex
	active   int
	stopping bool
	idle     time.Duration
	timer    *time.Timer
	stop     func()
}

func (l *lifetime) begin() bool {
	l.Lock()
	defer l.Unlock()
	if l.stopping {
		return false
	}
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.active++
	return true
}
func (l *lifetime) finished() {
	l.Lock()
	defer l.Unlock()
	l.active--
	if l.active != 0 || l.idle == 0 || l.stopping {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(l.idle, func() {
		l.Lock()
		defer l.Unlock()
		if l.timer == timer && l.active == 0 {
			l.stopping = true
			l.stop()
		}
	})
	l.timer = timer
}
func (l *lifetime) handle(ctx context.Context, c net.Conn, p *pilot, e endpoint, o localOptions) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	nonce := make([]byte, 65)
	if _, err := io.ReadFull(c, nonce[:33]); err != nil || nonce[0] > withoutSkill {
		return
	}
	rand.Read(nonce[33:])
	if _, err := c.Write(append(nonce[33:], e.proof(nonce, "server", o)...)); err != nil || !exchange(c, e.proof(nonce, "client", o)) {
		return
	}
	if nonce[0] == checkHealth {
		l.Lock()
		h := health{Mode: e.Mode, Version: version, State: "ready", PID: e.PID, Sessions: l.active}
		if l.idle > 0 {
			h.Idle = l.idle.String()
		}
		l.Unlock()
		json.NewEncoder(c).Encode(h)
		return
	}
	if !l.begin() {
		return
	}
	defer l.finished()
	o.noSkill = nonce[0] == withoutSkill
	s, err := newServer(&pilot{sharedState: p.sharedState}, o.deployment)
	if err != nil {
		return
	}
	if _, err = c.Write([]byte{1}); err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	// Run waits for the session and outstanding handlers before releasing its lease.
	s.Run(ctx, &mcp.IOTransport{Reader: c, Writer: c, MaxLineLength: 128 << 10})
}
func runLocal(ctx context.Context, dir string, o localOptions) error {
	dir, err := privateDir(dir, true)
	if err != nil {
		return err
	}
	lock, err := tryLock(dir, "owner.lock", true)
	if err != nil {
		return err
	}
	if lock == nil {
		return errors.New("local service already running")
	}
	defer lock.Close()
	p, err := openPilot(dir, systemVault{})
	if err != nil {
		return err
	}
	defer p.close()
	path := filepath.Join(dir, "rp.sock")
	state := filepath.Join(dir, "runtime.json")
	// Only the lifetime lock owner can retire a socket left by a crashed service.
	stale, err := staleSocket(dir)
	if err != nil {
		return err
	}
	if stale {
		if err = os.Remove(path); err != nil {
			return errIdentity
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer listener.Close()
	if os.Chmod(path, 0600) != nil {
		return errIdentity
	}
	st, err := os.Lstat(path)
	if err != nil {
		return errIdentity
	}
	e := endpoint{Socket: st.Sys().(*syscall.Stat_t).Ino, PID: os.Getpid(), UID: os.Geteuid(), Dir: dir, Version: version, Mode: "manual", Key: make([]byte, 32)}
	rand.Read(e.Key)
	if o.background {
		e.Mode = "auto"
	}
	data, _ := json.Marshal(e)
	if err = replaceFile(state, data); err != nil {
		return err
	}
	defer os.Remove(state)
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	l := &lifetime{active: 1, stop: cancel}
	if o.background {
		l.idle = o.idle
		os.Stdout.Write([]byte{1})
		os.Stdout.Close()
	}
	l.finished()
	go func() { <-ctx.Done(); listener.Close() }()
	var wg sync.WaitGroup
	for {
		c, err := listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				return err
			}
			break
		}
		wg.Add(1)
		go func() { defer wg.Done(); l.handle(ctx, c, p, e, o) }()
	}
	wg.Wait()
	return nil
}
