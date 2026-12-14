// Package policy classifies shell commands before assh runs them. It is a
// safety rail, not a sandbox: its job is to make destructive actions loud,
// require a human approval, and keep a read-only host read-only.
package policy

import (
	"regexp"
	"strings"
)

type Level string

const (
	Safe        Level = "safe"
	Caution     Level = "caution"
	Destructive Level = "destructive"
)

type Verdict struct {
	Level  Level  `json:"level"`
	Reason string `json:"reason"`
	Rule   string `json:"rule,omitempty"`
}

var destructivePatterns = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`(?i)\brm\s+(-[a-zA-Z-]*\s+)*(/|/\*|~|~/\*|--no-preserve-root)`), "递归删除根目录或家目录"},
	{regexp.MustCompile(`(?i)\bmkfs(\.\w+)?\b`), "格式化文件系统"},
	{regexp.MustCompile(`(?i)\bdd\b[^\n]*\bof=/dev/`), "直接写入块设备"},
	{regexp.MustCompile(`(?i)\b(?:fdisk|parted|sfdisk|gdisk)\b.*\b(?:mklabel|rm|delete|mkpart)\b`), "修改磁盘分区表"},
	{regexp.MustCompile(`(?i)\b(?:shutdown|reboot|poweroff|halt|telinit\s+[06])\b`), "重启或关闭服务器"},
	{regexp.MustCompile(`(?i)\bsystemctl\s+(?:stop|disable|mask|halt|poweroff|reboot)\b`), "停止或禁用系统服务"},
	{regexp.MustCompile(`(?i)\bservice\s+\S+\s+(?:stop|disable)\b`), "停止系统服务"},
	{regexp.MustCompile(`(?i)\b(?:killall|pkill)\b`), "批量终止进程"},
	{regexp.MustCompile(`(?i)\bkill\s+-9\s+1\b`), "终止 init 进程"},
	{regexp.MustCompile(`(?i)\b(?:userdel|groupdel)\b`), "删除用户或用户组"},
	{regexp.MustCompile(`(?i)\bpasswd\b`), "修改账户密码"},
	{regexp.MustCompile(`(?i)\b(?:iptables\s+-F|nft\s+flush|ufw\s+disable|firewall-cmd\s+--panic-on)\b`), "清空或关闭防火墙规则"},
	{regexp.MustCompile(`(?i)\bchmod\s+-R\s+777\s+/(?:\s|$)`), "把根目录改成所有人可写"},
	{regexp.MustCompile(`(?i)\b(?:DROP\s+(?:DATABASE|SCHEMA)|TRUNCATE\s+TABLE)\b`), "删除数据库或清空数据表"},
	{regexp.MustCompile(`(?i)\bDELETE\s+FROM\s+\S+\s*(?:;|$)`), "无 WHERE 条件的整表删除"},
	{regexp.MustCompile(`(?i)\b(?:docker\s+(?:rm|rmi|system\s+prune|volume\s+rm)|kubectl\s+delete)\b`), "删除容器、镜像或集群资源"},
	{regexp.MustCompile(`(?i)\bcrontab\s+-r\b`), "删除全部定时任务"},
	{regexp.MustCompile(`(?i)\b(?:apt-get|apt|yum|dnf|zypper|pacman)\s+.*\b(?:remove|purge|erase|-R|autoremove)\b`), "卸载系统软件包"},
	{regexp.MustCompile(`(?i)(?:^|\s)>\s*/etc/`), "覆写 /etc 下的系统配置"},
	{regexp.MustCompile(`(?i)\btruncate\s+-s\s*0\b`), "清空文件内容"},
	{regexp.MustCompile(`:\(\)\s*\{\s*:\|:&\s*\};:`), "fork 炸弹"},
	{regexp.MustCompile(`(?i)\bmv\s+/(?:\s|$)`), "移动根目录"},
}

var safeCommands = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "less": true, "more": true,
	"pwd": true, "whoami": true, "id": true, "uname": true, "uptime": true, "date": true,
	"free": true, "df": true, "du": true, "ps": true, "ss": true, "netstat": true,
	"ip": true, "ifconfig": true, "hostname": true, "nproc": true, "lscpu": true,
	"lsblk": true, "mount": true, "stat": true, "file": true, "wc": true, "sort": true,
	"uniq": true, "cut": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"diff": true, "md5sum": true, "sha1sum": true, "sha256sum": true, "cmp": true,
	"ping": true, "traceroute": true, "tracepath": true, "dig": true, "nslookup": true,
	"host": true, "getent": true, "which": true, "type": true, "command": true,
	"lsns": true, "lsof": true, "vmstat": true, "iostat": true, "mpstat": true,
	"pidstat": true, "sar": true, "journalctl": true, "dmesg": true,
	"timedatectl": true, "hostnamectl": true, "localectl": true, "loginctl": true,
	"find": true, "tree": true, "realpath": true, "readlink": true, "basename": true,
	"dirname": true, "echo": true, "printf": true, "true": true, "false": true,
	"test": true, "[": true, "exit": true, "sleep": true,
}

var safeSystemctl = map[string]bool{
	"status": true, "show": true, "list-units": true, "list-unit-files": true,
	"list-timers": true, "list-sockets": true, "list-dependencies": true,
	"is-active": true, "is-enabled": true, "is-failed": true, "cat": true,
	"show-environment": true,
}

var safeGit = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "branch": true,
	"remote": true, "tag": true, "rev-parse": true, "blame": true, "describe": true,
}

var safeDocker = map[string]bool{
	"ps": true, "logs": true, "images": true, "inspect": true, "version": true,
	"info": true, "port": true, "top": true, "stats": false,
}

var safeKubectl = map[string]bool{
	"get": true, "describe": true, "logs": true, "top": true, "version": true,
	"cluster-info": true, "explain": true, "api-resources": true,
}

var shellMeta = regexp.MustCompile(`[` + "`" + `]|\$\(|\$\{`)

// Classify returns a conservative verdict. Commands that use shell
// substitution or runtime evaluation are never called safe.
func Classify(command string) Verdict {
	c := strings.TrimSpace(command)
	if c == "" {
		return Verdict{Level: Caution, Reason: "空命令"}
	}
	for _, p := range destructivePatterns {
		if p.re.MatchString(c) {
			return Verdict{Level: Destructive, Reason: p.reason, Rule: "builtin"}
		}
	}
	if shellMeta.MatchString(c) {
		return Verdict{Level: Caution, Reason: "命令包含动态求值，可能隐藏写操作"}
	}
	lower := strings.ToLower(c)
	readersOnly := lowerReplaceComments(lower)
	segments := splitSegments(readersOnly)
	hasWriter := false
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if strings.Contains(seg, ">") {
			hasWriter = true
			break
		}
		fields := strings.Fields(seg)
		for len(fields) > 0 && strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "=") {
			fields = fields[1:]
		}
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "sudo" {
			return Verdict{Level: Caution, Reason: "以 sudo 提权执行"}
		}
		if !safeSegment(fields) {
			return Verdict{Level: Caution, Reason: "包含写操作、未在只读白名单中，或需要人工确认"}
		}
	}
	if hasWriter {
		return Verdict{Level: Caution, Reason: "输出重定向会修改文件"}
	}
	return Verdict{Level: Safe, Reason: "只读诊断命令"}
}

func safeSegment(f []string) bool {
	name := f[0]
	if name == "timeout" && len(f) > 1 {
		f = f[1:]
		for len(f) > 0 && strings.HasPrefix(f[0], "-") {
			f = f[1:]
		}
		if len(f) > 0 {
			f = f[1:] // the duration argument, e.g. timeout 5 rm …
		}
		if len(f) == 0 {
			return false
		}
		name = f[0]
	}
	if name == "systemctl" {
		if len(f) < 2 {
			return false
		}
		return safeSystemctl[f[1]]
	}
	if name == "journalctl" {
		for _, a := range f[1:] {
			if a == "-f" || a == "--follow" || strings.HasPrefix(a, "--vacuum") ||
				a == "--rotate" || a == "--flush" || a == "--sync" || a == "--relinquish-var" {
				return false
			}
		}
		return true
	}
	if name == "find" {
		for _, a := range f[1:] {
			if a == "-exec" || a == "-execdir" || a == "-delete" || a == "-ok" || a == "-fprint" || a == "-fprintf" || a == "-fprint0" || a == "-fls" {
				return false
			}
		}
		return true
	}
	if name == "git" {
		i := 1
		for i < len(f) && strings.HasPrefix(f[i], "-") {
			// -C <path>, --git-dir=<path>, -c key=value
			if f[i] == "-C" || f[i] == "-c" {
				i += 2
				continue
			}
			i++
		}
		if i >= len(f) {
			return false
		}
		return safeGit[f[i]]
	}
	if name == "docker" || name == "podman" {
		if len(f) < 2 {
			return false
		}
		return safeDocker[f[1]]
	}
	if name == "kubectl" {
		if len(f) < 2 {
			return false
		}
		return safeKubectl[f[1]]
	}
	if name == "crontab" {
		return len(f) >= 2 && f[1] == "-l"
	}
	if name == "echo" || name == "printf" {
		return true
	}
	// Several "read-only" tools mutate state when given the right
	// arguments; the bare name on the allowlist is not enough.
	switch name {
	case "ip":
		// ip addr/link/route show|list are reads; set/add/del/flush are not.
		for _, a := range f[1:] {
			switch a {
			case "set", "add", "del", "delete", "flush", "change", "replace":
				return false
			}
		}
		return true
	case "hostname":
		// Bare hostname (or -f/-i/-s/-d/-y/-A) reads; a positional sets it.
		for _, a := range f[1:] {
			if !strings.HasPrefix(a, "-") {
				return false
			}
		}
		return true
	case "timedatectl", "hostnamectl", "localectl", "loginctl":
		if len(f) < 2 {
			return true
		}
		switch f[1] {
		case "status", "show", "list-sessions", "list-users", "list-seats", "session-status", "user-status", "seat-status":
			return true
		}
		return false
	case "sort":
		for _, a := range f[1:] {
			if a == "-o" || strings.HasPrefix(a, "--output") || strings.HasPrefix(a, "-o") && len(a) > 2 {
				return false
			}
		}
		return true
	case "mount":
		// Bare mount lists; with arguments it mounts.
		return len(f) == 1 || (len(f) == 2 && (f[1] == "-l" || f[1] == "--show-labels"))
	case "date":
		for _, a := range f[1:] {
			if a == "-s" || strings.HasPrefix(a, "--set") {
				return false
			}
		}
		return true
	case "ping", "ping6":
		for _, a := range f[1:] {
			if a == "-f" {
				return false
			}
		}
		return true
	}
	return safeCommands[name]
}

func splitSegments(s string) []string {
	// Every shell command separator must split, including a single & and
	// newlines: "ls & rm -rf ./data" is two commands, not one safe ls.
	repl := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n", "&", "\n", "\r", "\n")
	return strings.Split(repl.Replace(s), "\n")
}

func lowerReplaceComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// NeedsApproval says whether the level must wait for a human. Caution
// (installs, redirects, restarts, anything not on the read-only allowlist)
// waits too, on every entry point — that is what README/SECURITY promise.
func NeedsApproval(l Level) bool { return l == Destructive || l == Caution }

// AllowedOnReadOnly says whether a read-only host may run this command.
func AllowedOnReadOnly(l Level) bool { return l == Safe }
