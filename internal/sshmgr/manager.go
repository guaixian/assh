package sshmgr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// Manager owns the connection pool and turns a stored host into a live SSH
// session. It never exposes decrypted credentials outside this package.
type Manager struct {
	db     *store.Store
	v      *vault.Vault
	redact *redact.Engine
	mu     sync.Mutex
	pool   map[string]*pooled
	maxOut int
	idle   time.Duration
}

type pooled struct {
	client   *ssh.Client
	lastUsed time.Time
	inUse    int
	key      string
}

func New(db *store.Store, v *vault.Vault, r *redact.Engine) *Manager {
	m := &Manager{db: db, v: v, redact: r, pool: map[string]*pooled{}, maxOut: 4 << 20, idle: 3 * time.Minute}
	go m.reaper()
	return m
}

func (m *Manager) reaper() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		m.mu.Lock()
		for k, p := range m.pool {
			if p.inUse == 0 && time.Since(p.lastUsed) > m.idle {
				_ = p.client.Close()
				delete(m.pool, k)
			}
		}
		m.mu.Unlock()
	}
}

// Close tears down every pooled connection.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.pool {
		_ = p.client.Close()
		delete(m.pool, k)
	}
}

func (m *Manager) Invalidate(hostID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.pool {
		if strings.HasPrefix(k, hostID+"|") {
			_ = p.client.Close()
			delete(m.pool, k)
		}
	}
}

func (m *Manager) poolKey(h store.Host) string {
	return fmt.Sprintf("%s|%s|%s|%d|%s|%s|%s|%d", h.ID, h.UpdatedAt.Format(time.RFC3339Nano), h.Addr, h.Port, h.Username, h.AuthType, h.Jump, len(h.PasswordEnc))
}

func (m *Manager) creds(h store.Host) (password, keyPass string, err error) {
	if h.PasswordEnc != "" {
		password, err = m.v.Decrypt(h.PasswordEnc)
		if err != nil {
			return "", "", err
		}
	}
	if h.KeyPassEnc != "" {
		keyPass, err = m.v.Decrypt(h.KeyPassEnc)
		if err != nil {
			return "", "", err
		}
	}
	return password, keyPass, nil
}

func (m *Manager) clientConfig(h store.Host) (*ssh.ClientConfig, error) {
	password, keyPass, err := m.creds(h)
	if err != nil {
		return nil, err
	}
	var auths []ssh.AuthMethod
	switch h.AuthType {
	case "key":
		keyPath := expand(h.KeyPath)
		if keyPath == "" {
			keyPath = filepath.Join(homeDir(), ".ssh", "id_ed25519")
		}
		b, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("read private key: %w", err)
		}
		var signer ssh.Signer
		if keyPass != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(b, []byte(keyPass))
		} else {
			signer, err = ssh.ParsePrivateKey(b)
		}
		if err != nil {
			return nil, fmt.Errorf("parse private key: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	case "agent":
		sock := h.AgentSock
		if sock == "" {
			sock = os.Getenv("SSH_AUTH_SOCK")
		}
		if sock == "" {
			return nil, errors.New("no SSH agent socket found (set SSH_AUTH_SOCK or the host's agent socket)")
		}
		conn, err := net.Dial("unix", sock)
		if err != nil {
			return nil, fmt.Errorf("connect to ssh agent: %w", err)
		}
		ag := agent.NewClient(conn)
		auths = append(auths, ssh.PublicKeysCallback(ag.Signers))
	default:
		if password == "" {
			return nil, errors.New("password is empty")
		}
		auths = append(auths, ssh.Password(password), ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			out := make([]string, len(questions))
			for i := range out {
				out[i] = password
			}
			return out, nil
		}))
	}
	// A password alongside a key is a legitimate fallback.
	if h.AuthType != "password" && password != "" {
		auths = append(auths, ssh.Password(password))
	}

	cfg := &ssh.ClientConfig{
		User:            h.Username,
		Auth:            auths,
		HostKeyCallback: m.hostKeyCallback(h),
		Timeout:         12 * time.Second,
	}
	return cfg, nil
}

func (m *Manager) hostKeyCallback(h store.Host) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if h.HostKey == "" {
			// Trust on first use, after the handshake proved possession.
			_, _ = m.db.Exec(`UPDATE hosts SET host_key=? WHERE id=? AND host_key=''`, fp, h.ID)
			return nil
		}
		if h.HostKey == fp {
			return nil
		}
		return fmt.Errorf("host key changed for %s: pinned %s, server offered %s; refuse to connect (verify the server, then clear the pin)", h.Name, h.HostKey, fp)
	}
}

func (m *Manager) dial(ctx context.Context, h store.Host, fresh bool) (*ssh.Client, error) {
	return m.dialSeen(ctx, h, fresh, map[string]bool{})
}

func (m *Manager) dialSeen(ctx context.Context, h store.Host, fresh bool, seen map[string]bool) (*ssh.Client, error) {
	if seen[h.ID] {
		return nil, fmt.Errorf("jump host loop detected at %s", h.Name)
	}
	seen[h.ID] = true
	key := m.poolKey(h)
	if !fresh {
		m.mu.Lock()
		if p, ok := m.pool[key]; ok {
			p.lastUsed, p.inUse = time.Now(), p.inUse+1
			m.mu.Unlock()
			return p.client, nil
		}
		m.mu.Unlock()
	}
	cfg, err := m.clientConfig(h)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(h.Addr, strconv.Itoa(h.Port))
	var client *ssh.Client
	if strings.TrimSpace(h.Jump) != "" {
		jump, err := m.resolveJump(ctx, h, seen)
		if err != nil {
			return nil, fmt.Errorf("jump host: %w", err)
		}
		conn, err := jump.Dial("tcp", addr)
		m.release(jump)
		if err != nil {
			// A dead jump connection must not stay pooled forever.
			m.evict(jump)
			return nil, fmt.Errorf("dial via jump: %w", err)
		}
		cc, chans, reqs, err := handshake(conn, addr, cfg, ctx)
		if err != nil {
			conn.Close()
			return nil, err
		}
		client = ssh.NewClient(cc, chans, reqs)
	} else {
		d := net.Dialer{Timeout: 12 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		cc, chans, reqs, err := handshake(conn, addr, cfg, ctx)
		if err != nil {
			conn.Close()
			return nil, err
		}
		client = ssh.NewClient(cc, chans, reqs)
	}
	m.mu.Lock()
	if old, ok := m.pool[key]; ok && old.client != client {
		// Another goroutine pooled a connection first and may already be
		// running commands on it. Keep theirs, drop ours.
		old.inUse++
		old.lastUsed = time.Now()
		m.mu.Unlock()
		_ = client.Close()
		return old.client, nil
	}
	m.pool[key] = &pooled{client: client, lastUsed: time.Now(), inUse: 1, key: key}
	m.mu.Unlock()
	return client, nil
}

// handshake bounds the SSH negotiation. A TCP connect can succeed while the
// peer stalls or never speaks SSH; ssh.NewClientConn has no deadline of its
// own, so without this a bad host could keep a run "running" forever.
func handshake(conn net.Conn, addr string, cfg *ssh.ClientConfig, ctx context.Context) (ssh.Conn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-stop:
		}
	}()
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	close(stop)
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		return nil, nil, nil, err
	}
	return cc, chans, reqs, nil
}

func (m *Manager) release(client *ssh.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.pool {
		if p.client == client {
			if p.inUse > 0 {
				p.inUse--
			}
			p.lastUsed = time.Now()
			return
		}
	}
}

func (m *Manager) evict(client *ssh.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.pool {
		if p.client == client {
			delete(m.pool, k)
			_ = client.Close()
			return
		}
	}
}

func (m *Manager) resolveJump(ctx context.Context, h store.Host, seen map[string]bool) (*ssh.Client, error) {
	spec := strings.TrimSpace(h.Jump)
	user := ""
	if i := strings.LastIndex(spec, "@"); i >= 0 {
		user, spec = spec[:i], spec[i+1:]
	}
	jumpName := spec
	port := 0
	if i := strings.LastIndex(spec, ":"); i >= 0 && !strings.Contains(spec[i+1:], "]") {
		if n, err := strconv.Atoi(spec[i+1:]); err == nil {
			jumpName, port = spec[:i], n
		}
	}
	var jh store.Host
	var err error
	if jh, err = m.db.HostByName(jumpName); err != nil {
		return nil, fmt.Errorf("jump host %q must be added as a server first", jumpName)
	}
	if user != "" {
		jh.Username = user
	}
	if port > 0 {
		jh.Port = port
	}
	return m.dialSeen(ctx, jh, false, seen)
}

// Test opens a fresh connection, validates the fingerprint and measures
// latency. It pins the key on first use.
func (m *Manager) Test(ctx context.Context, h store.Host) (time.Duration, string, error) {
	start := time.Now()
	cfg, err := m.clientConfig(h)
	if err != nil {
		return 0, "", err
	}
	addr := net.JoinHostPort(h.Addr, strconv.Itoa(h.Port))
	var client *ssh.Client
	var fp string
	cfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp = ssh.FingerprintSHA256(key)
		if h.HostKey == "" {
			_, _ = m.db.Exec(`UPDATE hosts SET host_key=? WHERE id=? AND host_key=''`, fp, h.ID)
			return nil
		}
		if h.HostKey != fp {
			return fmt.Errorf("host key changed: pinned %s, server offered %s", h.HostKey, fp)
		}
		return nil
	}
	if strings.TrimSpace(h.Jump) != "" {
		jump, err := m.resolveJump(ctx, h, map[string]bool{h.ID: true})
		if err != nil {
			return 0, "", err
		}
		conn, err := jump.Dial("tcp", addr)
		m.release(jump)
		if err != nil {
			m.evict(jump)
			return 0, "", err
		}
		cc, chans, reqs, err := handshake(conn, addr, cfg, ctx)
		if err != nil {
			conn.Close()
			return 0, "", err
		}
		client = ssh.NewClient(cc, chans, reqs)
	} else {
		d := net.Dialer{Timeout: 12 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return 0, "", err
		}
		cc, chans, reqs, err := handshake(conn, addr, cfg, ctx)
		if err != nil {
			conn.Close()
			return 0, "", err
		}
		client = ssh.NewClient(cc, chans, reqs)
	}
	_ = client.Close()
	return time.Since(start), fp, nil
}

// ExecResult is one command's outcome.
type ExecResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
	Duration  time.Duration
	Err       error
	TimedOut  bool
}

// Stream is told about output as it arrives. stream is "stdout" or "stderr".
type Stream func(stream string, chunk string)

func (m *Manager) Exec(ctx context.Context, h store.Host, command string, timeout time.Duration, stream Stream) (ExecResult, error) {
	// ExitCode starts at -1 ("never ran"), not 0: a dial/session failure
	// must never look like a successful exit to callers.
	res := ExecResult{ExitCode: -1}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := m.dial(ctx, h, false)
	if err != nil {
		return res, err
	}
	defer m.release(client)
	start := time.Now()
	sess, err := client.NewSession()
	if err != nil {
		m.Invalidate(h.ID)
		return res, err
	}
	defer sess.Close()
	out := &capWriter{limit: m.maxOut, stream: "stdout", fn: stream}
	errw := &capWriter{limit: m.maxOut, stream: "stderr", fn: stream}
	sess.Stdout = out
	sess.Stderr = errw
	if err := sess.Start(command); err != nil {
		return res, err
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		res.TimedOut = true
		_ = sess.Signal(ssh.SIGKILL)
		_ = sess.Close()
		err = <-done
	}
	res.Duration = time.Since(start)
	res.Stdout, res.Stderr, res.Truncated = out.String(), errw.String(), out.truncated || errw.truncated
	if err == nil {
		res.ExitCode = 0
	} else {
		var ee *ssh.ExitError
		switch {
		case errors.As(err, &ee):
			res.ExitCode = ee.ExitStatus()
		case errors.Is(err, io.EOF), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			res.ExitCode = -1
		default:
			var em *ssh.ExitMissingError
			if errors.As(err, &em) {
				res.ExitCode = -1
			} else {
				res.ExitCode = -1
			}
		}
	}
	if res.TimedOut {
		res.Err = fmt.Errorf("command timed out after %s", timeout)
	} else if err != nil && res.ExitCode < 0 {
		res.Err = err
	}
	return res, res.Err
}

type capWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	total     int64
	limit     int
	truncated bool
	stream    string
	fn        Stream
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.total += int64(len(p))
	if w.buf.Len() < w.limit {
		left := w.limit - w.buf.Len()
		if len(p) > left {
			w.buf.Write(p[:left])
			w.truncated = true
		} else {
			w.buf.Write(p)
		}
	} else {
		w.truncated = true
	}
	fn := w.fn
	stream := w.stream
	w.mu.Unlock()
	if fn != nil && len(p) > 0 {
		fn(stream, string(p))
	}
	return len(p), nil
}

func (w *capWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// --- PTY ---

type Terminal struct {
	sess   *ssh.Session
	stdin  io.WriteCloser
	pr     *io.PipeReader
	pw     *io.PipeWriter
	mu     sync.Mutex
	closed bool
}

func (m *Manager) OpenTerminal(ctx context.Context, h store.Host, cols, rows int) (*Terminal, error) {
	client, err := m.dial(ctx, h, false)
	if err != nil {
		return nil, err
	}
	sess, err := client.NewSession()
	if err != nil {
		m.release(client)
		return nil, err
	}
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		m.release(client)
		return nil, err
	}
	pr, pw := io.Pipe()
	sess.Stdout = pw
	sess.Stderr = pw
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		m.release(client)
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		sess.Close()
		m.release(client)
		return nil, err
	}
	t := &Terminal{sess: sess, stdin: stdin, pr: pr, pw: pw}
	go func() {
		_ = sess.Wait()
		t.mu.Lock()
		t.closed = true
		t.mu.Unlock()
		_ = pw.Close()
		m.release(client)
	}()
	return t, nil
}

func (t *Terminal) Read(p []byte) (int, error)  { return t.pr.Read(p) }
func (t *Terminal) Write(p []byte) (int, error) { return t.stdin.Write(p) }
func (t *Terminal) Resize(cols, rows int) error { return t.sess.WindowChange(rows, cols) }

func (t *Terminal) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.mu.Unlock()
	_ = t.sess.Close()
	_ = t.pw.Close()
	return nil
}

// --- SFTP ---

type FileInfo struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Dir     bool      `json:"dir"`
	Link    bool      `json:"link"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"modTime"`
}

func (m *Manager) withSFTP(ctx context.Context, h store.Host, fn func(*sftp.Client) error) error {
	client, err := m.dial(ctx, h, false)
	if err != nil {
		return err
	}
	defer m.release(client)
	sc, err := sftp.NewClient(client)
	if err != nil {
		return err
	}
	defer sc.Close()
	// SFTP operations ignore ctx once started; a wedged subsystem would
	// hang the handler and leak the pooled connection forever. Run the
	// op aside and evict the connection on timeout.
	done := make(chan error, 1)
	go func() { done <- fn(sc) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		m.evict(client)
		return ctx.Err()
	}
}

func (m *Manager) ListDir(ctx context.Context, h store.Host, path string) ([]FileInfo, error) {
	if path == "" {
		path = "."
	}
	out := []FileInfo{}
	err := m.withSFTP(ctx, h, func(sc *sftp.Client) error {
		info, err := sc.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			out = append(out, fileInfo(path, info))
			return nil
		}
		entries, err := sc.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			out = append(out, fileInfo(path+"/"+e.Name(), e))
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Dir != out[j].Dir {
				return out[i].Dir
			}
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
		return nil
	})
	return out, err
}

func fileInfo(p string, fi os.FileInfo) FileInfo {
	name := fi.Name()
	if i := strings.LastIndex(p, "/"); i >= 0 {
		name = p[i+1:]
	}
	return FileInfo{Name: name, Path: p, Dir: fi.IsDir(), Link: fi.Mode()&os.ModeSymlink != 0,
		Size: fi.Size(), Mode: fi.Mode().String(), ModTime: fi.ModTime()}
}

func (m *Manager) ReadFile(ctx context.Context, h store.Host, path string, max int64) ([]byte, error) {
	if max <= 0 {
		max = 512 << 10
	}
	var out []byte
	err := m.withSFTP(ctx, h, func(sc *sftp.Client) error {
		f, err := sc.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		out, err = io.ReadAll(io.LimitReader(f, max+1))
		if int64(len(out)) > max {
			out = out[:max]
			out = append(out, []byte("\n… (preview truncated)")...)
		}
		return err
	})
	return out, err
}

func (m *Manager) WriteFile(ctx context.Context, h store.Host, path string, r io.Reader) (int64, error) {
	var n int64
	err := m.withSFTP(ctx, h, func(sc *sftp.Client) error {
		if i := strings.LastIndex(path, "/"); i > 0 {
			_ = sc.MkdirAll(path[:i])
		}
		f, err := sc.Create(path)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err = io.Copy(f, r)
		return err
	})
	return n, err
}

func (m *Manager) Download(ctx context.Context, h store.Host, path string) (io.ReadCloser, int64, error) {
	client, err := m.dial(ctx, h, false)
	if err != nil {
		return nil, 0, err
	}
	sc, err := sftp.NewClient(client)
	if err != nil {
		m.release(client)
		return nil, 0, err
	}
	f, err := sc.Open(path)
	if err != nil {
		sc.Close()
		m.release(client)
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		sc.Close()
		m.release(client)
		return nil, 0, err
	}
	return &sftpReadCloser{f: f, sc: sc, client: client, m: m}, info.Size(), nil
}

type sftpReadCloser struct {
	f      io.ReadCloser
	sc     *sftp.Client
	client *ssh.Client
	m      *Manager
}

func (s *sftpReadCloser) Read(p []byte) (int, error) { return s.f.Read(p) }
func (s *sftpReadCloser) Close() error {
	err := s.f.Close()
	_ = s.sc.Close()
	s.m.release(s.client)
	return err
}

func (m *Manager) Mkdir(ctx context.Context, h store.Host, path string) error {
	return m.withSFTP(ctx, h, func(sc *sftp.Client) error { return sc.MkdirAll(path) })
}

func (m *Manager) Rename(ctx context.Context, h store.Host, from, to string) error {
	return m.withSFTP(ctx, h, func(sc *sftp.Client) error { return sc.Rename(from, to) })
}

func (m *Manager) Remove(ctx context.Context, h store.Host, path string, recursive bool) error {
	return m.withSFTP(ctx, h, func(sc *sftp.Client) error {
		if recursive {
			return sc.RemoveAll(path)
		}
		return sc.Remove(path)
	})
}

// --- probes ---

type Probe struct {
	Hostname    string   `json:"hostname"`
	OS          string   `json:"os"`
	Kernel      string   `json:"kernel"`
	Arch        string   `json:"arch"`
	Uptime      string   `json:"uptime"`
	Load1       float64  `json:"load1"`
	Load5       float64  `json:"load5"`
	Load15      float64  `json:"load15"`
	CPUs        int      `json:"cpus"`
	MemTotal    int64    `json:"memTotal"`
	MemUsed     int64    `json:"memUsed"`
	MemPercent  float64  `json:"memPercent"`
	SwapTotal   int64    `json:"swapTotal"`
	DiskTotal   int64    `json:"diskTotal"`
	DiskUsed    int64    `json:"diskUsed"`
	DiskPercent float64  `json:"diskPercent"`
	IPs         []string `json:"ips"`
	BootTime    string   `json:"bootTime"`
	HasDocker   bool     `json:"hasDocker"`
	HasSystemd  bool     `json:"hasSystemd"`
	Raw         string   `json:"raw,omitempty"`
}

const probeScript = `echo '@@hostname'; hostname -f 2>/dev/null || hostname
echo '@@os'; (cat /etc/os-release 2>/dev/null | sed -n 's/^PRETTY_NAME=//p' | tr -d '\"') || uname -s
echo '@@uname'; uname -srm
echo '@@uptime'; cat /proc/uptime 2>/dev/null || uptime
echo '@@load'; cat /proc/loadavg 2>/dev/null
echo '@@cpu'; nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null
echo '@@mem'; free -b 2>/dev/null
echo '@@disk'; df -Pk / 2>/dev/null
echo '@@ip'; hostname -I 2>/dev/null || ip -4 -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1
echo '@@boot'; uptime -s 2>/dev/null
echo '@@docker'; command -v docker 2>/dev/null
echo '@@systemd'; command -v systemctl 2>/dev/null`

func (m *Manager) Probe(ctx context.Context, h store.Host) (Probe, error) {
	r, err := m.Exec(ctx, h, probeScript, 20*time.Second, nil)
	if err != nil {
		return Probe{}, err
	}
	return parseProbe(r.Stdout), nil
}

func parseProbe(raw string) Probe {
	p := Probe{Raw: raw}
	sections := map[string]string{}
	cur := ""
	var b strings.Builder
	flush := func() {
		if cur != "" {
			sections[cur] = strings.TrimSpace(b.String())
		}
		b.Reset()
	}
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "@@") {
			flush()
			cur = strings.TrimPrefix(line, "@@")
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	flush()
	p.Hostname = sections["hostname"]
	p.OS = strings.Trim(sections["os"], `"`)
	p.Kernel = sections["uname"]
	parts := strings.Fields(p.Kernel)
	if len(parts) > 0 {
		p.Arch = parts[len(parts)-1]
	}
	// uptime seconds
	if f := strings.Fields(sections["uptime"]); len(f) > 0 {
		if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
			p.Uptime = humanDuration(time.Duration(sec) * time.Second)
		}
	}
	if f := strings.Fields(sections["load"]); len(f) >= 3 {
		p.Load1, _ = strconv.ParseFloat(f[0], 64)
		p.Load5, _ = strconv.ParseFloat(f[1], 64)
		p.Load15, _ = strconv.ParseFloat(f[2], 64)
	}
	p.CPUs, _ = strconv.Atoi(strings.TrimSpace(sections["cpu"]))
	// free -b: header, Mem:, Swap:
	for _, line := range strings.Split(sections["mem"], "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[0] == "Mem:" {
			p.MemTotal, _ = strconv.ParseInt(f[1], 10, 64)
			p.MemUsed, _ = strconv.ParseInt(f[2], 10, 64)
		}
		if len(f) >= 3 && f[0] == "Swap:" {
			p.SwapTotal, _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	if p.MemTotal > 0 {
		p.MemPercent = float64(p.MemUsed) / float64(p.MemTotal) * 100
	}
	// df -Pk: header then / line, 1024-byte blocks
	for _, line := range strings.Split(sections["disk"], "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[len(f)-1] == "/" {
			total, _ := strconv.ParseInt(f[1], 10, 64)
			used, _ := strconv.ParseInt(f[2], 10, 64)
			p.DiskTotal, p.DiskUsed = total*1024, used*1024
			if p.DiskTotal > 0 {
				p.DiskPercent = float64(p.DiskUsed) / float64(p.DiskTotal) * 100
			}
		}
	}
	p.IPs = strings.Fields(sections["ip"])
	p.BootTime = strings.TrimSpace(sections["boot"])
	p.HasDocker = strings.TrimSpace(sections["docker"]) != ""
	p.HasSystemd = strings.TrimSpace(sections["systemd"]) != ""
	return p
}

func humanDuration(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%d天 %d小时", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d小时 %d分", hours, mins)
	}
	return fmt.Sprintf("%d分", mins)
}

type Process struct {
	PID     int     `json:"pid"`
	User    string  `json:"user"`
	CPU     float64 `json:"cpu"`
	Mem     float64 `json:"mem"`
	RSSKB   int64   `json:"rssKb"`
	Elapsed string  `json:"elapsed"`
	Name    string  `json:"name"`
	Command string  `json:"command"`
}

func (m *Manager) Processes(ctx context.Context, h store.Host, limit int) ([]Process, error) {
	if limit <= 0 || limit > 300 {
		limit = 60
	}
	cmd := fmt.Sprintf(`ps -eo pid,user,pcpu,pmem,rss,etime,comm,args --sort=-pcpu --no-headers 2>/dev/null | head -n %d`, limit)
	r, err := m.Exec(ctx, h, cmd, 20*time.Second, nil)
	if err != nil && r.Stdout == "" {
		return nil, err
	}
	out := []Process{}
	for _, line := range strings.Split(r.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) < 7 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		if pid <= 0 {
			continue
		}
		cpu, _ := strconv.ParseFloat(f[2], 64)
		mem, _ := strconv.ParseFloat(f[3], 64)
		rss, _ := strconv.ParseInt(f[4], 10, 64)
		out = append(out, Process{PID: pid, User: f[1], CPU: cpu, Mem: mem, RSSKB: rss,
			Elapsed: f[5], Name: f[6], Command: strings.Join(f[7:], " ")})
	}
	return out, nil
}

type Service struct {
	Name        string `json:"name"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// ValidServiceName reports whether name is a plain systemd unit name with
// no shell metacharacters.
func ValidServiceName(name string) bool { return serviceNameRE.MatchString(name) }

var serviceNameRE = regexp.MustCompile(`^[A-Za-z0-9@_.:+-]+$`)

func (m *Manager) Services(ctx context.Context, h store.Host) ([]Service, error) {
	r, err := m.Exec(ctx, h, `systemctl list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null | head -n 200`, 20*time.Second, nil)
	if err != nil && r.Stdout == "" {
		return nil, err
	}
	out := []Service{}
	for _, line := range strings.Split(r.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || !strings.HasSuffix(f[0], ".service") {
			continue
		}
		desc := ""
		if len(f) > 5 {
			desc = strings.Join(f[5:], " ")
		}
		out = append(out, Service{Name: f[0], Load: f[1], Active: f[2], Sub: f[3], Description: desc})
	}
	return out, nil
}

func (m *Manager) ServiceAction(ctx context.Context, h store.Host, name, action string) (ExecResult, error) {
	if !serviceNameRE.MatchString(name) {
		return ExecResult{ExitCode: -1}, errors.New("invalid service name")
	}
	switch action {
	case "start", "stop", "restart", "reload", "enable", "disable", "status":
	default:
		return ExecResult{ExitCode: -1}, errors.New("invalid service action")
	}
	return m.Exec(ctx, h, "systemctl "+action+" "+name, 40*time.Second, nil)
}

func (m *Manager) ServiceLogs(ctx context.Context, h store.Host, name string, lines int) (string, error) {
	if !serviceNameRE.MatchString(name) {
		return "", errors.New("invalid service name")
	}
	if lines <= 0 || lines > 1000 {
		lines = 120
	}
	r, err := m.Exec(ctx, h, fmt.Sprintf("journalctl -u %s -n %d --no-pager 2>&1", name, lines), 25*time.Second, nil)
	return r.Stdout, err
}

type Container struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
	Ports  string `json:"ports"`
}

func (m *Manager) Containers(ctx context.Context, h store.Host) ([]Container, error) {
	r, err := m.Exec(ctx, h, `docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}' 2>/dev/null | head -n 100`, 20*time.Second, nil)
	if err != nil && r.Stdout == "" {
		return nil, err
	}
	out := []Container{}
	for _, line := range strings.Split(r.Stdout, "\n") {
		f := strings.SplitN(line, "|", 6)
		if len(f) < 5 || f[0] == "" {
			continue
		}
		c := Container{ID: f[0], Name: f[1], Image: f[2], State: f[3], Status: f[4]}
		if len(f) == 6 {
			c.Ports = f[5]
		}
		out = append(out, c)
	}
	return out, nil
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// ShellQuote is used when assh needs to wrap a command with cd.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
