package ai

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/store"
)

// Slash commands are deterministic shortcuts shared by the web chat, the
// CLI chat and MCP: they run without a model round-trip, so /health @web1
// works even before an AI provider is configured. Mentions (@host,
// @group:生产, @tag:db, @all) scope any message — slash or natural
// language — to specific servers, so nobody has to memorize host names:
// the web UI completes them, and the parser fuzzy-matches unique prefixes.

type SlashCommand struct {
	Name        string `json:"name"`
	Usage       string `json:"usage"`
	Description string `json:"description"`
	Recipe      string `json:"-"` // builtin recipe id, when the command runs one
}

func SlashCommands() []SlashCommand {
	return []SlashCommand{
		{Name: "help", Usage: "/help", Description: "列出所有 / 命令与 @ 用法"},
		{Name: "hosts", Usage: "/hosts", Description: "列出服务器、分组、标签与状态"},
		{Name: "health", Usage: "/health @主机", Description: "服务器体检：负载、内存、磁盘、失败服务", Recipe: "health"},
		{Name: "logs", Usage: "/logs @主机", Description: "最近 15 分钟错误日志", Recipe: "logs-errors"},
		{Name: "ports", Usage: "/ports @主机", Description: "监听端口与进程", Recipe: "ports"},
		{Name: "disk", Usage: "/disk @主机", Description: "磁盘占用 Top 目录", Recipe: "disk-hogs"},
		{Name: "docker", Usage: "/docker @主机", Description: "容器状态与资源占用", Recipe: "docker-ps"},
		{Name: "security", Usage: "/security @主机", Description: "登录失败、sudo、开放端口、可升级补丁", Recipe: "security"},
		{Name: "probe", Usage: "/probe @主机", Description: "采集系统信息并更新在线状态"},
		{Name: "run", Usage: "/run @主机 <命令>", Description: "直接执行命令（仍走风险分级与审批）"},
		{Name: "service", Usage: "/service @主机 <服务> [status|restart|…]", Description: "查看或操作 systemd 服务"},
		{Name: "history", Usage: "/history @主机", Description: "最近执行过的命令"},
	}
}

var mentionRE = regexp.MustCompile(`@([^\s@]+)`)

// ParseMentions extracts @host / @group:x / @tag:x / @all tokens, resolves
// them against hosts (exact name, then unique prefix, then unique
// substring), and returns the message with mentions removed.
func ParseMentions(msg string, hosts []store.Host) (clean string, ids []string, unknown []string) {
	seen := map[string]bool{}
	add := func(h store.Host) {
		if !seen[h.ID] {
			seen[h.ID] = true
			ids = append(ids, h.ID)
		}
	}
	clean = mentionRE.ReplaceAllStringFunc(msg, func(tok string) string {
		name := strings.TrimRight(tok[1:], "，。、；：,.!?！？)）]")
		lower := strings.ToLower(name)
		switch {
		case lower == "all" || name == "全部" || name == "所有":
			for _, h := range hosts {
				add(h)
			}
		case strings.HasPrefix(lower, "group:") || strings.HasPrefix(lower, "g:"):
			g := name[strings.Index(name, ":")+1:]
			matched := false
			for _, h := range hosts {
				if strings.EqualFold(h.Group, g) {
					add(h)
					matched = true
				}
			}
			if !matched {
				unknown = append(unknown, tok)
			}
		case strings.HasPrefix(lower, "tag:") || strings.HasPrefix(lower, "t:"):
			t := name[strings.Index(name, ":")+1:]
			matched := false
			for _, h := range hosts {
				for _, tag := range h.Tags {
					if strings.EqualFold(tag, t) {
						add(h)
						matched = true
					}
				}
			}
			if !matched {
				unknown = append(unknown, tok)
			}
		default:
			if h, ok := matchHost(name, hosts); ok {
				add(h)
			} else {
				unknown = append(unknown, tok)
				return tok // leave unknown mentions in the text for the model
			}
		}
		return ""
	})
	clean = strings.Join(strings.Fields(clean), " ")
	return clean, ids, unknown
}

func matchHost(name string, hosts []store.Host) (store.Host, bool) {
	lower := strings.ToLower(name)
	for _, h := range hosts {
		if h.ID == name || strings.EqualFold(h.Name, name) || strings.EqualFold(h.Addr, name) {
			return h, true
		}
	}
	var prefix, substr []store.Host
	for _, h := range hosts {
		hn := strings.ToLower(h.Name)
		if strings.HasPrefix(hn, lower) {
			prefix = append(prefix, h)
		} else if strings.Contains(hn, lower) {
			substr = append(substr, h)
		}
	}
	if len(prefix) == 1 {
		return prefix[0], true
	}
	if len(prefix) == 0 && len(substr) == 1 {
		return substr[0], true
	}
	return store.Host{}, false
}

// runSlash executes a slash command deterministically. handled=false means
// the message is not a slash command and should go to the model.
func (e *Engine) runSlash(ctx context.Context, msg string, hostIDs []string, opt ChatOptions) (string, bool) {
	if !strings.HasPrefix(msg, "/") {
		return "", false
	}
	fields := strings.Fields(msg)
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	rest := strings.TrimSpace(strings.TrimPrefix(msg, fields[0]))
	hosts, _ := e.db.Hosts()
	byID := map[string]store.Host{}
	for _, h := range hosts {
		byID[h.ID] = h
	}
	var targets []store.Host
	for _, id := range hostIDs {
		if h, ok := byID[id]; ok {
			targets = append(targets, h)
		}
	}
	needHosts := func() (string, bool) {
		if len(targets) > 0 {
			return "", true
		}
		if len(hosts) == 1 {
			targets = hosts
			return "", true
		}
		var names []string
		for _, h := range hosts {
			names = append(names, "@"+h.Name)
		}
		sort.Strings(names)
		return "请用 @ 指定服务器，例如 `/" + name + " " + firstOr(names, "@主机") + "`。可用：" + strings.Join(names, " ") + "，也可以 @group:分组、@tag:标签、@all。", false
	}
	via := opt.Via
	if via == "" {
		via = "web"
	}
	runOnTargets := func(command string) string {
		var b strings.Builder
		for _, h := range targets {
			out, _ := e.execute(ctx, h, command, 90*time.Second, opt, via)
			fmt.Fprintf(&b, "### %s\n\n```\n%s\n```\n\n", h.Name, strings.TrimSpace(out))
		}
		return strings.TrimSpace(b.String())
	}

	for _, cmd := range SlashCommands() {
		if cmd.Name != name {
			continue
		}
		switch name {
		case "help":
			var b strings.Builder
			b.WriteString("**/ 命令**（不经过 AI，直接执行；破坏性操作仍需审批）\n\n")
			for _, c := range SlashCommands() {
				fmt.Fprintf(&b, "- `%s` — %s\n", c.Usage, c.Description)
			}
			if e.plugins != nil {
				for _, mf := range e.plugins.Discover() {
					if mf.Error != "" || !e.db.PluginEnabled(mf.ID, true) {
						continue
					}
					for _, pc := range mf.Commands {
						fmt.Fprintf(&b, "- `/%s` — %s（插件 %s）\n", pc.Name, pc.Description, mf.Name)
					}
				}
			}
			b.WriteString("\n**@ 指定服务器**：`@主机名`（支持唯一前缀）、`@group:分组`、`@tag:标签`、`@all`，可多个。自然语言里也能用，例如“@web1 @db1 检查磁盘”。")
			return b.String(), true
		case "hosts":
			if len(hosts) == 0 {
				return "还没有服务器，先在「服务器」页添加。", true
			}
			var b strings.Builder
			for _, h := range hosts {
				ro := ""
				if h.ReadOnly {
					ro = " · 只读"
				}
				fmt.Fprintf(&b, "- **@%s** %s@%s:%d · 分组 %s · 标签 %s · %s%s\n",
					h.Name, h.Username, h.Addr, h.Port, orDash(h.Group), orDash(strings.Join(h.Tags, ",")), orDash(h.LastStatus), ro)
			}
			return strings.TrimSpace(b.String()), true
		case "probe":
			if msg, ok := needHosts(); !ok {
				return msg, true
			}
			var b strings.Builder
			for _, h := range targets {
				p, err := e.mgr.Probe(ctx, h)
				if err != nil {
					fmt.Fprintf(&b, "- **%s** 采集失败：%s\n", h.Name, err)
					continue
				}
				_ = e.db.HostStatus(h.ID, "online", 0)
				fmt.Fprintf(&b, "- **%s** %s · 负载 %.2f · 内存 %.0f%% · 磁盘 %.0f%%\n",
					h.Name, p.OS, p.Load1, p.MemPercent, p.DiskPercent)
			}
			return strings.TrimSpace(b.String()), true
		case "run":
			if rest == "" {
				return "用法：`/run @主机 <命令>`", true
			}
			if msg, ok := needHosts(); !ok {
				return msg, true
			}
			return runOnTargets(rest), true
		case "service":
			parts := strings.Fields(rest)
			if len(parts) == 0 {
				return "用法：`/service @主机 <服务> [status|start|stop|restart|enable|disable]`", true
			}
			if msg, ok := needHosts(); !ok {
				return msg, true
			}
			action := "status"
			if len(parts) > 1 {
				action = parts[1]
			}
			var b strings.Builder
			for _, h := range targets {
				out, _ := e.runTool(ctx, "service_action",
					fmt.Sprintf(`{"host":%q,"service":%q,"action":%q}`, h.Name, parts[0], action), opt)
				fmt.Fprintf(&b, "### %s · %s %s\n\n```\n%s\n```\n\n", h.Name, parts[0], action, strings.TrimSpace(out))
			}
			return strings.TrimSpace(b.String()), true
		case "history":
			if msg, ok := needHosts(); !ok {
				return msg, true
			}
			var b strings.Builder
			for _, h := range targets {
				out, _ := e.runTool(ctx, "get_history", fmt.Sprintf(`{"host":%q}`, h.Name), opt)
				fmt.Fprintf(&b, "### %s\n\n```\n%s\n```\n\n", h.Name, strings.TrimSpace(out))
			}
			return strings.TrimSpace(b.String()), true
		default: // recipe commands
			if msg, ok := needHosts(); !ok {
				return msg, true
			}
			for _, r := range plugin.BuiltinRecipes() {
				if r.ID == cmd.Recipe {
					return runOnTargets(r.Command), true
				}
			}
			return "命令暂不可用：" + name, true
		}
	}
	// Plugin-registered commands (recipe/command packs). The shell text
	// still goes through execute(): policy grading + approval apply, and
	// a declared caution/destructive risk forces approval regardless.
	if e.plugins != nil {
		for _, mf := range e.plugins.Discover() {
			if mf.Error != "" || !e.db.PluginEnabled(mf.ID, true) {
				continue
			}
			for _, pc := range mf.Commands {
				if pc.Name != name {
					continue
				}
				if msg, ok := needHosts(); !ok {
					return msg, true
				}
				cmd := pc.Command
				if strings.Contains(cmd, "{{args}}") {
					cmd = strings.ReplaceAll(cmd, "{{args}}", rest)
				} else if rest != "" {
					cmd = cmd + " " + rest
				}
				popt := opt
				if pc.Risk == "caution" || pc.Risk == "destructive" {
					popt.ForceApprove = true
				}
				var b strings.Builder
				for _, h := range targets {
					out, _ := e.execute(ctx, h, cmd, 90*time.Second, popt, via)
					fmt.Fprintf(&b, "### %s · /%s（插件 %s）\n\n```\n%s\n```\n\n", h.Name, pc.Name, mf.Name, strings.TrimSpace(out))
				}
				return strings.TrimSpace(b.String()), true
			}
		}
	}
	return "未知命令 `/" + name + "`，输入 `/help` 查看可用命令。", true
}

func firstOr(list []string, fallback string) string {
	if len(list) > 0 {
		return list[0]
	}
	return fallback
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
