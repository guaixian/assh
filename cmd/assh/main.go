// assh is a local-first SSH operations console for humans and AI agents.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/oulanxian/assh/internal/ai"
	"github.com/oulanxian/assh/internal/app"
	"github.com/oulanxian/assh/internal/config"
	"github.com/oulanxian/assh/internal/mcp"
	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/policy"
	"github.com/oulanxian/assh/internal/server"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/update"
	"github.com/oulanxian/assh/internal/util"
	"github.com/oulanxian/assh/web"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"serve"}
	}
	switch args[0] {
	case "serve":
		cmdServe(args[1:])
	case "status":
		cmdStatus(args[1:])
	case "token":
		cmdToken(args[1:])
	case "host", "hosts":
		cmdHost(args[1:])
	case "run", "exec":
		cmdRun(args[1:])
	case "history":
		cmdHistory(args[1:])
	case "put":
		cmdPut(args[1:], false)
	case "get":
		cmdPut(args[1:], true)
	case "chat":
		cmdChat(args[1:])
	case "mcp":
		cmdMCP(args[1:])
	case "daemon":
		cmdDaemon(args[1:])
	case "update":
		cmdUpdate(args[1:])
	case "import-ssh":
		cmdImportSSH(args[1:])
	case "plugins":
		cmdPlugins(args[1:])
	case "version", "--version", "-v":
		fmt.Println("assh", app.Version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", args[0])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Print(`assh —— 本地优先的 AI SSH 运维台

用法:
  assh serve [--addr 127.0.0.1] [--port 3470] [--no-auth] [--open]
  assh status
  assh token [--rotate]
  assh host ls
  assh host add --name NAME --addr HOST --user USER [--auth password|key|agent]
                 [--password PASS] [--key PATH] [--key-pass PASS] [--port 22]
                 [--group G] [--tags a,b] [--jump HOST] [--readonly] [--check]
  assh host rm NAME
  assh host check [NAME|--all]
  assh run [--timeout 60] [--yes] [--json] HOST 'COMMAND'
  assh history [HOST] [--limit 20]
  assh put HOST LOCAL REMOTE
  assh get HOST REMOTE LOCAL
  assh chat [--hosts a,b] [--session ID] [--yes] [MESSAGE]
  assh mcp [--yes]                  # stdio MCP server for AI agents
  assh plugins [search|install|remove]
  assh daemon [serve 参数]          # 守护进程：崩溃自愈、更新后自动重启
  assh update [--check]             # 从 GitHub 拉取最新版并替换本程序
  assh import-ssh [PATH]
  assh version

环境变量:
  ASSH_HOME   覆盖 ~/.assh
`)
}

func homeFlag(fs *flag.FlagSet) *string {
	return fs.String("home", "", "数据目录（默认 ~/.assh 或 $ASSH_HOME）")
}

func pathsFor(home string) config.Paths {
	if home == "" {
		return config.Default()
	}
	return config.Paths{
		Root:    home,
		DB:      filepath.Join(home, "assh.db"),
		Key:     filepath.Join(home, "key"),
		Token:   filepath.Join(home, "token"),
		Plugins: filepath.Join(home, "plugins"),
		Logs:    filepath.Join(home, "logs"),
	}
}

func openApp(home string) *app.App {
	a, err := app.Open(pathsFor(home))
	if err != nil {
		fatal(err)
	}
	return a
}

func fatal(v any) {
	fmt.Fprintln(os.Stderr, "✗", v)
	os.Exit(1)
}

func isLoopbackAddr(addr string) bool {
	if addr == "localhost" {
		return true
	}
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// --- serve ---

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	home := homeFlag(fs)
	addr := fs.String("addr", "127.0.0.1", "监听地址")
	port := fs.Int("port", 3470, "监听端口")
	noAuth := fs.Bool("no-auth", false, "关闭本地访问令牌（不推荐）")
	allowUnsafe := fs.Bool("allow-unsafe-no-auth", false, "允许在非回环地址上关闭令牌（极不推荐）")
	open := fs.Bool("open", false, "启动后打开浏览器")
	_ = fs.Parse(args)

	if *noAuth && !*allowUnsafe && !isLoopbackAddr(*addr) {
		fatal("--no-auth 只能监听回环地址；非回环监听请保留令牌，或显式加 --allow-unsafe-no-auth")
	}
	p := pathsFor(*home)
	a := openApp(*home)
	defer a.Close()
	token, err := app.Token(p)
	if err != nil {
		fatal(err)
	}
	if *noAuth {
		token = ""
	}
	srv := server.New(server.Deps{
		DB: a.DB, V: a.V, Redact: a.Redact, Mgr: a.Mgr, AI: a.AI, Plugins: a.Plugins,
		WebFS: web.FS, Token: token, TokenFile: p.Token, NoAuth: *noAuth, Version: app.Version, DataDir: p.Root,
	})
	srv.BaseURL = fmt.Sprintf("http://%s:%d", *addr, *port)
	if !*noAuth {
		_ = config.SaveCLI(config.CLIConfig{URL: srv.BaseURL, Token: token})
	}
	mux := http.NewServeMux()
	mux.Handle("/", srv.Handler())
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", *addr, *port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	url := srv.BaseURL
	if token != "" {
		url += "/?key=" + token
	} else {
		url += "/"
	}
	fmt.Printf("assh %s 已启动\n", app.Version)
	fmt.Printf("  控制台   %s\n", url)
	fmt.Printf("  数据目录 %s\n", p.Root)
	if *noAuth {
		fmt.Printf("  API      %s/api  (⚠ 无令牌保护)\n", srv.BaseURL)
	} else {
		fmt.Printf("  API      %s/api  (Authorization: Bearer <token>)\n", srv.BaseURL)
	}
	fmt.Println("  按 Ctrl+C 停止")
	if *open {
		go openBrowser(url)
	}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}()
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fatal(err)
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

// --- status / token ---

func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	cfg, err := config.LoadCLI()
	if err != nil {
		fmt.Println("服务未启动（找不到 CLI 配置）")
		return
	}
	req, _ := http.NewRequest("GET", cfg.URL+"/api/state", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		fmt.Println("服务未响应:", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fmt.Println("服务返回", resp.Status)
		return
	}
	var st struct {
		Hosts  []store.HostView `json:"hosts"`
		Stats  store.Stats      `json:"stats"`
		Server store.ServerInfo `json:"server"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		fatal(err)
	}
	p := pathsFor(*home)
	fmt.Printf("assh %s  运行中\n", st.Server.Version)
	fmt.Printf("  地址    %s\n", cfg.URL)
	fmt.Printf("  主机    %d 台（在线 %d）\n", st.Stats.Hosts, st.Stats.Online)
	fmt.Printf("  今日    %d 条命令，失败 %d\n", st.Stats.RunsToday, st.Stats.FailedToday)
	fmt.Printf("  待审批  %d\n", st.Stats.Pending)
	fmt.Printf("  数据    %s\n", p.Root)
}

func cmdToken(args []string) {
	fs := flag.NewFlagSet("token", flag.ExitOnError)
	home := homeFlag(fs)
	rotate := fs.Bool("rotate", false, "重新生成访问令牌")
	_ = fs.Parse(args)
	p := pathsFor(*home)
	var t string
	var err error
	if *rotate {
		t, err = app.RotateToken(p)
	} else {
		t, err = app.Token(p)
	}
	if err != nil {
		fatal(err)
	}
	cfg, _ := config.LoadCLI()
	fmt.Println(t)
	if cfg.URL != "" {
		if *rotate {
			cfg.Token = t
			_ = config.SaveCLI(cfg)
		}
		fmt.Printf("控制台地址: %s/?key=%s\n", cfg.URL, t)
	}
}

// --- host ---

func cmdHost(args []string) {
	if len(args) == 0 {
		fmt.Println("用法: assh host ls|add|rm|check")
		return
	}
	switch args[0] {
	case "ls", "list":
		hostList(args[1:])
	case "add":
		hostAdd(args[1:])
	case "rm", "remove", "delete":
		hostRemove(args[1:])
	case "check":
		hostCheck(args[1:])
	default:
		fmt.Println("未知 host 子命令:", args[0])
	}
}

func hostList(args []string) {
	fs := flag.NewFlagSet("host ls", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	a := openApp(*home)
	defer a.Close()
	hosts, err := a.DB.Hosts()
	if err != nil {
		fatal(err)
	}
	if len(hosts) == 0 {
		fmt.Println("还没有服务器。添加：assh host add --name web1 --addr 10.0.0.5 --user root --password '...'")
		return
	}
	w := 0
	for _, h := range hosts {
		if len(h.Name) > w {
			w = len(h.Name)
		}
	}
	for _, h := range hosts {
		status := "○"
		if h.LastStatus == "online" && time.Since(h.LastSeen) < 15*time.Minute {
			status = "●"
		}
		ro := ""
		if h.ReadOnly {
			ro = " [只读]"
		}
		fmt.Printf("%s %-*s  %s@%s:%d  %s%s\n", status, w, h.Name, h.Username, h.Addr, h.Port, h.Group, ro)
	}
}

func hostAdd(args []string) {
	fs := flag.NewFlagSet("host add", flag.ExitOnError)
	home := homeFlag(fs)
	name := fs.String("name", "", "名称")
	addr := fs.String("addr", "", "地址")
	port := fs.Int("port", 22, "端口")
	user := fs.String("user", "", "用户名")
	auth := fs.String("auth", "password", "password|key|agent")
	password := fs.String("password", "", "密码（留空则交互输入）")
	key := fs.String("key", "", "私钥路径")
	keyPass := fs.String("key-pass", "", "私钥口令")
	group := fs.String("group", "", "分组")
	tags := fs.String("tags", "", "标签，逗号分隔")
	jump := fs.String("jump", "", "跳板机")
	readOnly := fs.Bool("readonly", false, "只读模式")
	check := fs.Bool("check", false, "添加后立即连接测试")
	_ = fs.Parse(args)
	if *name == "" || *addr == "" || *user == "" {
		fatal("--name --addr --user 都是必填")
	}
	a := openApp(*home)
	defer a.Close()
	h := store.Host{
		ID: util.ID("host"), Name: *name, Addr: *addr, Port: *port, Username: *user,
		AuthType: *auth, KeyPath: *key, Jump: *jump, Group: *group,
		Tags: splitCSV(*tags), ReadOnly: *readOnly,
	}
	if h.AuthType == "password" && *password == "" {
		fmt.Print("密码: ")
		pw, _ := readLine()
		*password = pw
	}
	if h.AuthType == "key" && h.KeyPath == "" {
		h.KeyPath = filepath.Join(homeDir(), ".ssh", "id_ed25519")
	}
	if *password != "" {
		enc, err := a.V.Encrypt(*password)
		if err != nil {
			fatal(err)
		}
		h.PasswordEnc = enc
		a.Redact.Remember("PASSWORD", *password)
	}
	if *keyPass != "" {
		enc, err := a.V.Encrypt(*keyPass)
		if err != nil {
			fatal(err)
		}
		h.KeyPassEnc = enc
		a.Redact.Remember("KEY_PASSPHRASE", *keyPass)
	}
	if err := store.ValidateHost(&h); err != nil {
		fatal(err)
	}
	if err := a.DB.SaveHost(&h); err != nil {
		fatal(err)
	}
	fmt.Printf("✓ 已添加 %s (%s@%s:%d)\n", h.Name, h.Username, h.Addr, h.Port)
	if *check {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		lat, fp, err := a.Mgr.Test(ctx, h)
		if err != nil {
			_ = a.DB.HostStatus(h.ID, "offline", 0)
			fmt.Println("✗ 连接失败:", err)
			os.Exit(1)
		}
		_ = a.DB.HostStatus(h.ID, "online", lat.Milliseconds())
		fmt.Printf("✓ 连接成功 %.0fms\n  主机指纹 %s\n", float64(lat.Milliseconds()), fp)
	}
}

func hostRemove(args []string) {
	fs := flag.NewFlagSet("host rm", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	if fs.NArg() == 0 {
		fatal("用法: assh host rm NAME")
	}
	a := openApp(*home)
	defer a.Close()
	h := mustFindHost(a, fs.Arg(0))
	if err := a.DB.DeleteHost(h.ID); err != nil {
		fatal(err)
	}
	fmt.Println("✓ 已删除", h.Name)
}

func hostCheck(args []string) {
	fs := flag.NewFlagSet("host check", flag.ExitOnError)
	home := homeFlag(fs)
	all := fs.Bool("all", false, "检查全部主机")
	_ = fs.Parse(args)
	a := openApp(*home)
	defer a.Close()
	hosts, err := a.DB.Hosts()
	if err != nil {
		fatal(err)
	}
	if !*all {
		if fs.NArg() == 0 {
			fatal("用法: assh host check NAME 或 --all")
		}
		hosts = []store.Host{mustFindHost(a, fs.Arg(0))}
	}
	fail := 0
	for _, h := range hosts {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		lat, fp, err := a.Mgr.Test(ctx, h)
		cancel()
		if err != nil {
			fail++
			_ = a.DB.HostStatus(h.ID, "offline", 0)
			fmt.Printf("✗ %-20s %v\n", h.Name, err)
			continue
		}
		_ = a.DB.HostStatus(h.ID, "online", lat.Milliseconds())
		fmt.Printf("✓ %-20s %4dms  %s\n", h.Name, lat.Milliseconds(), fp)
	}
	if fail > 0 {
		os.Exit(1)
	}
}

// --- run ---

func cmdRun(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	home := homeFlag(fs)
	timeout := fs.Int("timeout", 60, "超时秒数")
	yes := fs.Bool("yes", false, "跳过审批确认")
	asJSON := fs.Bool("json", false, "输出 JSON")
	_ = fs.Parse(args)
	if fs.NArg() < 2 {
		fatal("用法: assh run HOST 'COMMAND'")
	}
	hostRef := fs.Arg(0)
	command := strings.Join(fs.Args()[1:], " ")
	a := openApp(*home)
	defer a.Close()
	h := mustFindHost(a, hostRef)
	v, err := guard(a, h, command)
	if err != nil {
		fatal(err)
	}
	if policy.NeedsApproval(v.Level) && !*yes && a.DB.Setting("security.approvals") != "auto" {
		fmt.Printf("⚠ 风险等级 %s：%s\n  主机 %s\n  命令 %s\n继续执行？[y/N] ", v.Level, v.Reason, h.Name, command)
		ans, _ := readLine()
		if !strings.EqualFold(strings.TrimSpace(ans), "y") && !strings.EqualFold(strings.TrimSpace(ans), "yes") {
			fmt.Println("已取消")
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeout+15)*time.Second)
	defer cancel()
	run := &store.Run{ID: util.ID("run"), HostID: h.ID, HostName: h.Name, Command: command,
		Via: "cli", Risk: string(v.Level), Actor: "cli", Status: "running", StartedAt: time.Now().UTC()}
	_ = a.DB.SaveRun(run)
	var out strings.Builder
	res, err := a.Mgr.Exec(ctx, h, command, time.Duration(*timeout)*time.Second, func(stream, chunk string) {
		out.WriteString(chunk)
		if !*asJSON {
			if stream == "stderr" {
				_, _ = os.Stderr.WriteString(chunk)
			} else {
				_, _ = os.Stdout.WriteString(chunk)
			}
		}
	})
	run.Stdout, run.Stderr, run.ExitCode = res.Stdout, res.Stderr, res.ExitCode
	run.Truncated, run.DurationMS = res.Truncated, res.Duration.Milliseconds()
	run.FinishedAt = time.Now().UTC()
	switch {
	case res.TimedOut:
		run.Status = "timeout"
	case err != nil:
		run.Status = "error"
	case res.ExitCode != 0:
		run.Status = "failed"
	default:
		run.Status = "success"
	}
	_ = a.DB.SaveRun(run)
	if run.Status == "error" || run.Status == "timeout" {
		_ = a.DB.HostStatus(h.ID, "offline", 0)
	} else {
		_ = a.DB.HostStatus(h.ID, "online", run.DurationMS)
	}
	_ = a.DB.Audit(&store.AuditEntry{Actor: "cli", Action: "run", HostID: h.ID, Detail: command, Risk: string(v.Level)})
	if *asJSON {
		b, _ := json.MarshalIndent(run, "", "  ")
		fmt.Println(string(b))
	} else if !strings.HasSuffix(out.String(), "\n") && out.Len() > 0 {
		fmt.Println()
	}
	if run.Status != "success" {
		os.Exit(1)
	}
}

func cmdHistory(args []string) {
	fs := flag.NewFlagSet("history", flag.ExitOnError)
	home := homeFlag(fs)
	limit := fs.Int("limit", 20, "条数")
	_ = fs.Parse(args)
	a := openApp(*home)
	defer a.Close()
	f := store.RunFilter{Limit: *limit}
	if fs.NArg() > 0 {
		f.HostID = mustFindHost(a, fs.Arg(0)).ID
	}
	runs, total, err := a.DB.Runs(f)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("%d 条记录（显示 %d 条）\n", total, len(runs))
	for _, r := range runs {
		fmt.Printf("%s  %-14s %-7s %3d  %s\n", r.StartedAt.Local().Format("01-02 15:04:05"),
			r.HostName, r.Status, r.ExitCode, util.Truncate(r.Command, 90))
	}
}

func cmdPut(args []string, download bool) {
	fs := flag.NewFlagSet("put", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	if fs.NArg() < 3 {
		if download {
			fatal("用法: assh get HOST REMOTE LOCAL")
		}
		fatal("用法: assh put HOST LOCAL REMOTE")
	}
	a := openApp(*home)
	defer a.Close()
	h := mustFindHost(a, fs.Arg(0))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if download {
		remote, local := fs.Arg(1), fs.Arg(2)
		rc, size, err := a.Mgr.Download(ctx, h, remote)
		if err != nil {
			fatal(err)
		}
		defer rc.Close()
		f, err := os.Create(local)
		if err != nil {
			fatal(err)
		}
		defer f.Close()
		n, err := copyTo(f, rc)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("✓ %s → %s (%d/%d 字节)\n", remote, local, n, size)
		_ = a.DB.Audit(&store.AuditEntry{Actor: "cli", Action: "file.download", HostID: h.ID, Detail: remote})
		return
	}
	local, remote := fs.Arg(1), fs.Arg(2)
	f, err := os.Open(local)
	if err != nil {
		fatal(err)
	}
	defer f.Close()
	n, err := a.Mgr.WriteFile(ctx, h, remote, f)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("✓ %s → %s (%d 字节)\n", local, remote, n)
	_ = a.DB.Audit(&store.AuditEntry{Actor: "cli", Action: "file.upload", HostID: h.ID, Detail: remote})
}

// --- chat ---

func cmdChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	home := homeFlag(fs)
	hostsFlag := fs.String("hosts", "", "选中的主机，逗号分隔")
	session := fs.String("session", "", "继续已有会话")
	yes := fs.Bool("yes", false, "自动批准所有操作（危险）")
	_ = fs.Parse(args)
	msg := strings.Join(fs.Args(), " ")
	a := openApp(*home)
	defer a.Close()
	if strings.TrimSpace(msg) == "" {
		msg = "请先列出所有服务器，给出当前健康概览。"
	}
	opt := ai.ChatOptions{Actor: "cli", Via: "cli", AutoApprove: *yes || a.DB.Setting("security.approvals") == "auto"}
	streamed := false
	opt.Emit = func(kind string, data any) {
		switch kind {
		case "delta":
			if m, ok := data.(map[string]any); ok {
				if s, ok := m["text"].(string); ok && s != "" {
					streamed = true
					fmt.Print(s)
				}
			}
		case "tool_start":
			if m, ok := data.(map[string]any); ok {
				fmt.Printf("\n\x1b[2m↳ 调用工具 %v\x1b[0m\n", m["name"])
			}
		case "approval":
			if ap, ok := data.(*store.Approval); ok {
				fmt.Printf("\n⚠ 需要审批 [%s] %s: %s\n", ap.Risk, ap.HostName, ap.Command)
			}
		case "done":
			fmt.Println()
		case "error":
			if m, ok := data.(map[string]any); ok {
				fmt.Fprintln(os.Stderr, "\n✗", m["message"])
			}
		}
	}
	if !*yes {
		opt.Approve = func(ctx context.Context, ap *store.Approval) (bool, error) {
			fmt.Printf("批准执行 %q？[y/N] ", ap.Command)
			ans, _ := readLine()
			return strings.EqualFold(strings.TrimSpace(ans), "y"), nil
		}
	}
	if !a.AI.Configured() && !strings.HasPrefix(strings.TrimSpace(msg), "/") {
		fmt.Println("请先配置 AI：assh serve 后在「设置 → AI」中填写（/ 命令不需要 AI，例如 assh chat /help）")
		return
	}
	res, err := a.AI.Chat(context.Background(), ai.ChatRequest{
		SessionID: *session, Message: msg, HostIDs: splitCSV(*hostsFlag),
	}, opt)
	if err != nil {
		fatal(err)
	}
	if res.Message != "" && !streamed {
		fmt.Println(res.Message)
	}
}

// --- mcp ---

func cmdMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	home := homeFlag(fs)
	yes := fs.Bool("yes", false, "自动批准所有操作（危险）")
	_ = fs.Parse(args)
	a := openApp(*home)
	defer a.Close()
	srv := mcp.New(mcp.Deps{
		AI: a.AI, DB: a.DB, Version: app.Version, AutoApprove: *yes,
	})
	if err := srv.Serve(os.Stdin, os.Stdout); err != nil {
		fatal(err)
	}
}

// --- import ssh config ---

func cmdImportSSH(args []string) {
	fs := flag.NewFlagSet("import-ssh", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	path := filepath.Join(homeDir(), ".ssh", "config")
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	}
	a := openApp(*home)
	defer a.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		fatal(err)
	}
	blocks := util.ParseSSHConfig(string(b))
	have := map[string]bool{}
	if hosts, err := a.DB.Hosts(); err == nil {
		for _, h := range hosts {
			have[strings.ToLower(h.Name)] = true
		}
	}
	n := 0
	for _, b := range blocks {
		if have[strings.ToLower(b.Alias)] {
			continue
		}
		h := store.Host{ID: util.ID("host"), Name: b.Alias, Addr: b.Values["hostname"],
			Port: 22, Username: b.Values["user"], AuthType: "agent", Group: "导入",
			KeyPath: b.Values["identityfile"], Jump: b.Values["proxyjump"]}
		if h.Addr == "" {
			h.Addr = b.Alias
		}
		if h.Username == "" {
			h.Username = os.Getenv("USER")
		}
		if p, err := strconv.Atoi(b.Values["port"]); err == nil {
			h.Port = p
		}
		if h.KeyPath != "" {
			h.AuthType = "key"
		}
		if store.ValidateHost(&h) != nil {
			continue
		}
		if a.DB.SaveHost(&h) == nil {
			n++
			have[strings.ToLower(h.Name)] = true
			fmt.Println("✓ 导入", h.Name, "→", h.Addr)
		}
	}
	fmt.Printf("完成，新增 %d 台服务器\n", n)
}

func cmdPlugins(args []string) {
	fs := flag.NewFlagSet("plugins", flag.ExitOnError)
	home := homeFlag(fs)
	_ = fs.Parse(args)
	a := openApp(*home)
	if rest := fs.Args(); len(rest) > 0 {
		defer a.Close()
		ctx := context.Background()
		switch rest[0] {
		case "search":
			q := strings.Join(rest[1:], " ")
			if idx, err := a.Plugins.FetchIndex(ctx, ""); err == nil {
				for _, e := range idx.Plugins {
					if q == "" || strings.Contains(strings.ToLower(e.Name+e.Description), strings.ToLower(q)) {
						fmt.Printf("%-18s v%-8s %s\n", e.ID, e.Version, e.Description)
					}
				}
			} else {
				fmt.Fprintln(os.Stderr, "索引拉取失败:", err)
			}
			if gh, err := a.Plugins.SearchGitHub(ctx, q); err == nil {
				for _, e := range gh {
					fmt.Printf("%-18s ★%-7d %s（GitHub）\n", e.Source.Repo, e.Stars, e.Description)
				}
			}
			return
		case "install":
			if len(rest) < 2 {
				fatal("用法: assh plugins install <owner/repo | GitHub URL>")
			}
			src, err := plugin.ParseSource(rest[1])
			if err != nil {
				fatal(err)
			}
			mf, err := a.Plugins.Install(ctx, src)
			if err != nil {
				fatal(err)
			}
			_ = a.DB.SetPluginEnabled(mf.ID, mf.Type != "tool")
			fmt.Printf("已安装 %s v%s（%s）\n", mf.Name, mf.Version, mf.Type)
			return
		case "remove", "uninstall":
			if len(rest) < 2 {
				fatal("用法: assh plugins remove <id>")
			}
			if err := a.Plugins.Uninstall(rest[1]); err != nil {
				fatal(err)
			}
			fmt.Println("已卸载", rest[1])
			return
		}
	}
	defer a.Close()
	mfs := a.Plugins.Discover()
	fmt.Println("插件目录:", a.Plugins.Dir())
	if len(mfs) == 0 {
		fmt.Println("（还没有插件；把插件目录放进上述路径）")
	} else {
		for _, mf := range mfs {
			state := "禁用"
			if a.DB.PluginEnabled(mf.ID, true) {
				state = "启用"
			}
			line := fmt.Sprintf("%-18s %-8s %s", mf.ID, state, mf.Name)
			if mf.Version != "" {
				line += " v" + mf.Version
			}
			if mf.Error != "" {
				line += "  ✗ " + mf.Error
			}
			fmt.Println(line)
		}
	}
}

// --- helpers ---

func mustFindHost(a *app.App, ref string) store.Host {
	if h, err := a.DB.Host(ref); err == nil {
		return h
	}
	h, err := a.DB.HostByName(ref)
	if err != nil {
		fatal(fmt.Sprintf("找不到服务器 %q", ref))
	}
	return h
}

func guard(a *app.App, h store.Host, command string) (policy.Verdict, error) {
	v := policy.Classify(command)
	if a.DB.Setting("security.readonly_all") == "true" && !policy.AllowedOnReadOnly(v.Level) {
		return v, fmt.Errorf("全局只读模式已开启，仅允许只读诊断命令")
	}
	if h.ReadOnly && !policy.AllowedOnReadOnly(v.Level) {
		return v, fmt.Errorf("该主机是只读模式，仅允许只读诊断命令")
	}
	return v, nil
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

var stdinReader *bufio.Reader

func readLine() (string, error) {
	if stdinReader == nil {
		stdinReader = bufio.NewReader(os.Stdin)
	}
	s, err := stdinReader.ReadString('\n')
	if err != nil && s == "" {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

func copyTo(dst *os.File, src interface{ Read([]byte) (int, error) }) (int64, error) {
	buf := make([]byte, 64*1024)
	var n int64
	for {
		k, err := src.Read(buf)
		if k > 0 {
			w, werr := dst.Write(buf[:k])
			n += int64(w)
			if werr != nil {
				return n, werr
			}
		}
		if err != nil {
			if err.Error() == "EOF" {
				return n, nil
			}
			return n, err
		}
	}
}

// --- daemon supervisor + self-update ---

// cmdDaemon is the kernel manager: it runs `assh serve` as a child,
// restarts it on crash with backoff, and immediately relaunches it
// after an in-place update swaps the binary (child exit code 42).
// Any arguments are passed through to serve.
func cmdDaemon(args []string) {
	exe, err := os.Executable()
	if err != nil {
		fatal(err)
	}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	backoff := time.Second
	for {
		cmd := exec.Command(exe, append([]string{"serve"}, args...)...)
		cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		cmd.Env = append(os.Environ(), "ASSH_SUPERVISED=1")
		if err := cmd.Start(); err != nil {
			fatal(err)
		}
		fmt.Printf("assh daemon: 内核已启动 pid=%d（更新后自动重启，Ctrl+C 停止）\n", cmd.Process.Pid)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		started := time.Now()
		select {
		case sig := <-sigCh:
			fmt.Println("assh daemon: 收到", sig, "，停止内核")
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
			return
		case err := <-done:
			code := cmd.ProcessState.ExitCode()
			if code == update.ExitRestart {
				fmt.Println("assh daemon: 内核已更新，重启中…")
				backoff = time.Second
				continue
			}
			if code == 0 {
				fmt.Println("assh daemon: 内核正常退出")
				return
			}
			if time.Since(started) > time.Minute {
				backoff = time.Second
			}
			fmt.Printf("assh daemon: 内核异常退出（%v），%s 后重启\n", err, backoff)
			select {
			case <-sigCh:
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

func cmdUpdate(args []string) {
	checkOnly := len(args) > 0 && (args[0] == "--check" || args[0] == "check")
	ctx := context.Background()
	chk := &update.Checker{}
	st := chk.Check(ctx, app.Version)
	if st.Error != "" {
		fatal("检查更新失败: " + st.Error)
	}
	fmt.Printf("当前版本 %s，最新版本 %s\n", st.Current, st.Latest.Version)
	if !st.Available {
		fmt.Println("已经是最新版本。")
		return
	}
	if checkOnly {
		fmt.Println("有新版本，运行 assh update 升级。")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		fatal(err)
	}
	fmt.Println("正在下载", st.Latest.AssetName, "…")
	if err := chk.Apply(ctx, st.Latest, exe); err != nil {
		fatal(err)
	}
	fmt.Printf("已升级到 %s（旧版备份为 %s.bak）。重启 assh 后生效。\n", st.Latest.Version, exe)
}
