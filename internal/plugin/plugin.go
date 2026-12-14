// Package plugin hosts assh extensions.
//
// A plugin is a directory under ~/.assh/plugins/<id>/ with a plugin.json
// manifest and an executable. assh speaks newline-delimited JSON-RPC to the
// process over stdin/stdout. Plugins are ordinary local processes: they run
// with the same privileges as assh, so users are told to review them first.
//
// Protocol:
//
//	{"jsonrpc":"2.0","id":1,"method":"initialize","params":{...}}
//	{"jsonrpc":"2.0","id":1,"result":{"ok":true}}
//	{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"...","arguments":{...}}}
//	{"jsonrpc":"2.0","id":2,"result":{"content":"...", "data": {...}}}
package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Risk        string         `json:"risk,omitempty"`
}

type Manifest struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Author      string          `json:"author,omitempty"`
	Homepage    string          `json:"homepage,omitempty"`
	Type        string          `json:"type,omitempty"` // recipe | command | tool
	Command     []string        `json:"command"`
	Commands    []PluginCommand `json:"commands,omitempty"`
	Tools       []Tool          `json:"tools"`
	Permissions Permissions     `json:"permissions,omitempty"`
	Source      Source          `json:"source,omitempty"`
	Pages       []string        `json:"pages,omitempty"`
	Enabled     bool            `json:"enabled"`
	Dir         string          `json:"-"`
	Error       string          `json:"error,omitempty"`
}

type Manager struct {
	mu    sync.Mutex
	dir   string
	cache map[string]*Manifest

	// Market endpoints; overridable in tests.
	HTTP         *http.Client
	RawBase      string
	CodeloadBase string
	APIBase      string
}

func NewManager(dir string) *Manager {
	return &Manager{dir: dir, cache: map[string]*Manifest{}}
}

func (m *Manager) Dir() string { return m.dir }

// Discover scans the plugin directory. A broken plugin is still listed, with
// its error, so the user can see why it does not load.
func (m *Manager) Discover() []*Manifest {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return []*Manifest{}
	}
	out := make([]*Manifest, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(m.dir, e.Name())
		b, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
		if err != nil {
			continue
		}
		var mf Manifest
		if err := json.Unmarshal(b, &mf); err != nil {
			out = append(out, &Manifest{ID: e.Name(), Name: e.Name(), Dir: dir, Error: "plugin.json 无效: " + err.Error()})
			continue
		}
		if mf.ID == "" {
			mf.ID = e.Name()
		}
		if mf.Name == "" {
			mf.Name = mf.ID
		}
		mf.Dir = dir
		if seen[mf.ID] {
			continue // duplicate plugin id: first one wins, deterministically
		}
		seen[mf.ID] = true
		out = append(out, &mf)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Error == "") != (out[j].Error == "") {
			return out[i].Error == ""
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	m.cache = map[string]*Manifest{}
	for _, mf := range out {
		m.cache[mf.ID] = mf
	}
	// Return copies: callers annotate Enabled etc. and must not race
	// with concurrent readers of the cached manifests.
	copies := make([]*Manifest, len(out))
	for i, mf := range out {
		c := *mf
		copies[i] = &c
	}
	return copies
}

func (m *Manager) Get(id string) (*Manifest, bool) {
	m.mu.Lock()
	mf, ok := m.cache[id]
	m.mu.Unlock()
	if ok {
		return mf, true
	}
	for _, mf := range m.Discover() {
		if mf.ID == id {
			return mf, true
		}
	}
	return nil, false
}

type rpcReq struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type CallResult struct {
	Content string         `json:"content"`
	Data    map[string]any `json:"data,omitempty"`
}

// Call starts the plugin, initializes it, invokes one tool and shuts down.
// A short-lived process keeps plugins stateless and easy to reason about.
func (m *Manager) Call(ctx context.Context, mf *Manifest, tool string, args map[string]any, env []string) (CallResult, error) {
	if mf.Error != "" {
		return CallResult{}, errors.New(mf.Error)
	}
	if len(mf.Command) == 0 {
		return CallResult{}, errors.New("plugin has no command")
	}
	// The whole call is bounded: a plugin that never answers is killed,
	// not waited on forever.
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mf.Command[0], mf.Command[1:]...)
	cmd.Dir = mf.Dir
	cmd.Env = append(os.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return CallResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return CallResult{}, err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return CallResult{}, err
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	lines := make(chan []byte, 16)
	go func() {
		defer close(lines)
		for sc.Scan() {
			b := make([]byte, len(sc.Bytes()))
			copy(b, sc.Bytes())
			select {
			case lines <- b:
			case <-ctx.Done():
				return
			}
		}
	}()

	write := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		_, err = stdin.Write(b)
		return err
	}
	read := func(wantID int) (rpcResp, error) {
		deadline := time.NewTimer(30 * time.Second)
		defer deadline.Stop()
		for {
			var line []byte
			select {
			case b, ok := <-lines:
				if !ok {
					return rpcResp{}, errors.New("plugin exited before responding")
				}
				line = b
			case <-deadline.C:
				return rpcResp{}, errors.New("plugin timed out")
			case <-ctx.Done():
				return rpcResp{}, errors.New("plugin timed out")
			}
			var r rpcResp
			if err := json.Unmarshal(line, &r); err != nil {
				continue // tolerate plugin logging to stdout
			}
			if r.ID != wantID {
				continue
			}
			if r.Error != nil {
				return r, errors.New(r.Error.Message)
			}
			return r, nil
		}
	}

	if err := write(rpcReq{JSONRPC: "2.0", ID: 1, Method: "initialize", Params: map[string]any{
		"protocolVersion": "1", "client": "assh",
	}}); err != nil {
		return CallResult{}, err
	}
	if _, err := read(1); err != nil {
		return CallResult{}, err
	}
	if err := write(rpcReq{JSONRPC: "2.0", ID: 2, Method: "tools/call", Params: map[string]any{
		"name": tool, "arguments": args,
	}}); err != nil {
		return CallResult{}, err
	}
	resp, err := read(2)
	if err != nil {
		return CallResult{}, err
	}
	var out struct {
		Content string         `json:"content"`
		Data    map[string]any `json:"data"`
		Text    string         `json:"text"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		// A plugin may return a plain JSON value.
		return CallResult{Content: string(resp.Result)}, nil
	}
	if out.Content == "" {
		out.Content = out.Text
	}
	if len(out.Content) > 20000 {
		out.Content = out.Content[:20000] + "\n[truncated]"
	}
	_ = write(rpcReq{JSONRPC: "2.0", ID: 3, Method: "shutdown"})
	return CallResult{Content: out.Content, Data: out.Data}, nil
}

// OpsTools are the built-in recipe tools assh always ships with. They are not
// plugins; they live in code so the product is useful out of the box.
type Recipe struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Tags        []string `json:"tags"`
	Risk        string   `json:"risk"`
}

func BuiltinRecipes() []Recipe {
	return []Recipe{
		{ID: "health", Name: "服务器体检", Description: "负载、内存、磁盘、连接数与最近重启", Tags: []string{"诊断"}, Risk: "safe",
			Command: `echo '== uptime =='; uptime; echo; echo '== memory =='; free -h; echo; echo '== disk =='; df -h; echo; echo '== top cpu =='; ps -eo pcpu,pmem,pid,comm --sort=-pcpu | head -n 8; echo; echo '== failed units =='; systemctl --failed --no-pager 2>/dev/null | head -n 20`},
		{ID: "logs-errors", Name: "最近错误日志", Description: "过去 15 分钟的 journal 错误与内核告警", Tags: []string{"日志"}, Risk: "safe",
			Command: `journalctl --since '15 min ago' -p err --no-pager 2>/dev/null | tail -n 120; dmesg -T 2>/dev/null | tail -n 40`},
		{ID: "ports", Name: "监听端口", Description: "所有监听中的 TCP/UDP 端口及对应进程", Tags: []string{"网络"}, Risk: "safe",
			Command: `ss -tulpn 2>/dev/null || netstat -tulpn 2>/dev/null`},
		{ID: "disk-hogs", Name: "磁盘占用 Top", Description: "找出占用空间最多的目录", Tags: []string{"磁盘"}, Risk: "safe",
			Command: `du -xhd2 / 2>/dev/null | sort -rh | head -n 25`},
		{ID: "docker-ps", Name: "容器状态", Description: "所有容器与资源占用", Tags: []string{"容器"}, Risk: "safe",
			Command: `docker ps -a --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null; echo; docker stats --no-stream 2>/dev/null | head -n 20`},
		{ID: "security", Name: "安全检查", Description: "登录失败、sudo 记录、开放端口、可升级补丁", Tags: []string{"安全"}, Risk: "safe",
			Command: `echo '== failed logins =='; lastb 2>/dev/null | head -n 15; echo; echo '== sudo =='; journalctl -t sudo --since '1 day ago' --no-pager 2>/dev/null | tail -n 30; echo; echo '== updates =='; (apt list --upgradable 2>/dev/null || dnf check-update 2>/dev/null) | head -n 20`},
	}
}
