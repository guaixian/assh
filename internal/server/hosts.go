package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oulanxian/assh/internal/policy"
	"github.com/oulanxian/assh/internal/sshmgr"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

type hostInput struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Addr      string   `json:"addr"`
	Port      int      `json:"port"`
	Username  string   `json:"username"`
	AuthType  string   `json:"authType"`
	Password  *string  `json:"password"`
	KeyPath   string   `json:"keyPath"`
	KeyPass   *string  `json:"keyPass"`
	AgentSock string   `json:"agentSock"`
	Jump      string   `json:"jump"`
	Group     string   `json:"group"`
	Tags      []string `json:"tags"`
	Note      string   `json:"note"`
	ReadOnly  bool     `json:"readOnly"`
	ForgetKey bool     `json:"forgetKey"`
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.hostViews()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, hosts)
}

func cleanTags(in []string) []string {
	m := map[string]bool{}
	var out []string
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || m[strings.ToLower(t)] {
			continue
		}
		m[strings.ToLower(t)] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) {
	var in hostInput
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	h := store.Host{
		ID: util.ID("host"), Name: strings.TrimSpace(in.Name), Addr: strings.TrimSpace(in.Addr),
		Port: in.Port, Username: strings.TrimSpace(in.Username), AuthType: in.AuthType,
		KeyPath: strings.TrimSpace(in.KeyPath), AgentSock: strings.TrimSpace(in.AgentSock),
		Jump: strings.TrimSpace(in.Jump), Group: strings.TrimSpace(in.Group), Tags: cleanTags(in.Tags),
		Note: in.Note, ReadOnly: in.ReadOnly,
	}
	if h.Port == 0 {
		h.Port = 22
	}
	if h.AuthType == "" {
		h.AuthType = "password"
	}
	if err := store.ValidateHost(&h); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if h.AuthType == "password" && (in.Password == nil || *in.Password == "") {
		writeErr(w, 400, "密码认证需要填写密码")
		return
	}
	if in.Password != nil && *in.Password != "" {
		enc, err := s.V.Encrypt(*in.Password)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		h.PasswordEnc = enc
		s.Redact.Remember("PASSWORD", *in.Password)
	}
	if in.KeyPass != nil && *in.KeyPass != "" {
		enc, err := s.V.Encrypt(*in.KeyPass)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		h.KeyPassEnc = enc
		s.Redact.Remember("KEY_PASSPHRASE", *in.KeyPass)
	}
	if err := s.DB.SaveHost(&h); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "human", "host.create", h.ID, h.Name, "")
	s.Hub.Publish("hosts_changed", map[string]any{"reason": "created", "id": h.ID})
	writeJSON(w, 201, s.view(h))
}

func (s *Server) updateHost(w http.ResponseWriter, r *http.Request) {
	old, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	var in hostInput
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	h := old
	h.Name = strings.TrimSpace(in.Name)
	h.Addr = strings.TrimSpace(in.Addr)
	h.Port = in.Port
	h.Username = strings.TrimSpace(in.Username)
	h.AuthType = in.AuthType
	h.KeyPath = strings.TrimSpace(in.KeyPath)
	h.AgentSock = strings.TrimSpace(in.AgentSock)
	h.Jump = strings.TrimSpace(in.Jump)
	h.Group = strings.TrimSpace(in.Group)
	h.Tags = cleanTags(in.Tags)
	h.Note = in.Note
	h.ReadOnly = in.ReadOnly
	if h.Port == 0 {
		h.Port = 22
	}
	if h.AuthType == "" {
		h.AuthType = "password"
	}
	if err := store.ValidateHost(&h); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if in.ForgetKey {
		h.HostKey = ""
	}
	if in.Password != nil {
		// Empty string clears the saved password; omitted keeps it.
		if *in.Password == "" {
			oldPass, _ := s.V.Decrypt(old.PasswordEnc)
			if oldPass != "" {
				s.Redact.Forget(oldPass)
			}
			h.PasswordEnc = ""
		} else {
			enc, err := s.V.Encrypt(*in.Password)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			h.PasswordEnc = enc
			s.Redact.Remember("PASSWORD", *in.Password)
		}
	}
	if in.KeyPass != nil {
		if *in.KeyPass == "" {
			h.KeyPassEnc = ""
		} else {
			enc, err := s.V.Encrypt(*in.KeyPass)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			h.KeyPassEnc = enc
			s.Redact.Remember("KEY_PASSPHRASE", *in.KeyPass)
		}
	}
	if err := s.DB.SaveHost(&h); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.Mgr.Invalidate(h.ID)
	s.audit(r, "human", "host.update", h.ID, h.Name, "")
	s.Hub.Publish("hosts_changed", map[string]any{"reason": "updated", "id": h.ID})
	writeJSON(w, 200, s.view(h))
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	pass, _ := s.V.Decrypt(h.PasswordEnc)
	if pass != "" {
		s.Redact.Forget(pass)
	}
	s.Mgr.Invalidate(h.ID)
	if err := s.DB.DeleteHost(h.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "human", "host.delete", h.ID, h.Name, "")
	s.Hub.Publish("hosts_changed", map[string]any{"reason": "deleted", "id": h.ID})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) checkHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	lat, fp, err := s.Mgr.Test(ctx, h)
	if err != nil {
		_ = s.DB.HostStatus(h.ID, "offline", 0)
		s.Hub.Publish("hosts_changed", map[string]any{"reason": "check", "id": h.ID, "online": false})
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "latencyMs": 0})
		return
	}
	_ = s.DB.HostStatus(h.ID, "online", lat.Milliseconds())
	s.audit(r, "human", "host.check", h.ID, h.Name, "")
	s.Hub.Publish("hosts_changed", map[string]any{"reason": "check", "id": h.ID, "online": true, "latencyMs": lat.Milliseconds()})
	writeJSON(w, 200, map[string]any{"ok": true, "latencyMs": lat.Milliseconds(), "fingerprint": fp})
}

func (s *Server) forgetKey(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	h.HostKey = ""
	if err := s.DB.SaveHost(&h); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.Mgr.Invalidate(h.ID)
	s.audit(r, "human", "host.forget-key", h.ID, h.Name, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) probeHost(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	p, err := s.Mgr.Probe(r.Context(), h)
	if err != nil {
		_ = s.DB.HostStatus(h.ID, "offline", 0)
		writeErr(w, 502, err.Error())
		return
	}
	_ = s.DB.HostStatus(h.ID, "online", 0)
	s.Hub.Publish("host_probe", map[string]any{"hostId": h.ID, "host": h.Name, "probe": p})
	writeJSON(w, 200, p)
}

func (s *Server) processes(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ps, err := s.Mgr.Processes(r.Context(), h, limit)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, ps)
}

func (s *Server) services(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	svc, err := s.Mgr.Services(r.Context(), h)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, svc)
}

func (s *Server) serviceLogs(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	out, err := s.Mgr.ServiceLogs(r.Context(), h, r.URL.Query().Get("name"), n)
	if err != nil && out == "" {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"output": out})
}

func (s *Server) serviceAction(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	var in struct {
		Service  string `json:"service"`
		Action   string `json:"action"`
		Approved bool   `json:"approved"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !sshmgr.ValidServiceName(in.Service) {
		writeErr(w, 400, "服务名不合法")
		return
	}
	switch in.Action {
	case "status", "start", "stop", "restart", "reload", "enable", "disable":
	default:
		writeErr(w, 400, "操作不合法")
		return
	}
	cmd := "systemctl " + in.Action + " " + in.Service
	verdict, err := s.guardCommand(h, cmd)
	if err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	if in.Action == "status" {
		verdict = policy.Verdict{Level: policy.Safe, Reason: "只读服务状态查询"}
	}
	if policy.NeedsApproval(verdict.Level) {
		if s.autoApprove() {
			s.audit(r, "human", "approval.auto", h.ID, cmd, string(verdict.Level))
		} else {
			ap := &store.Approval{ID: util.ID("ap"), HostID: h.ID, HostName: h.Name, Command: cmd,
				Risk: string(verdict.Level), Reason: verdict.Reason, Actor: "human", Status: "pending"}
			_ = s.DB.SaveApproval(ap)
			s.PendingWeb.put(ap.ID, &execIntent{Host: h, Command: cmd, Timeout: 90 * time.Second})
			s.Hub.Publish("approval", ap)
			writeJSON(w, 202, map[string]any{"approval": ap})
			return
		}
	}
	runID := s.execAsync(h, cmd, 90*time.Second, "web", "human", "")
	writeJSON(w, 202, map[string]any{"runId": runID})
}

func (s *Server) containers(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	cs, err := s.Mgr.Containers(r.Context(), h)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, cs)
}

// --- ssh config import ---

type sshBlock struct {
	Alias  string
	Values map[string]string
}

func parseSSHConfig(data string) []sshBlock {
	var blocks []sshBlock
	var curs []*sshBlock
	for _, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Both "Key value" and "Key=value" are legal ssh_config syntax.
		var key, val string
		if i := strings.Index(line, "="); i > 0 && !strings.Contains(line[:i], " ") {
			key = strings.ToLower(strings.TrimSpace(line[:i]))
			val = strings.TrimSpace(line[i+1:])
		} else {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			key = strings.ToLower(fields[0])
			val = strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
			val = strings.TrimPrefix(val, "=")
			val = strings.TrimSpace(val)
		}
		if key == "host" {
			curs = nil
			for _, n := range strings.Fields(val) {
				if strings.Contains(n, "*") || strings.Contains(n, "?") {
					continue
				}
				blocks = append(blocks, sshBlock{Alias: n, Values: map[string]string{}})
				curs = append(curs, &blocks[len(blocks)-1])
			}
			// "Host *" defaults block: curs stays nil, do not pollute.
			continue
		}
		for _, cur := range curs {
			cur.Values[key] = val
		}
	}
	return blocks
}

func (s *Server) importSSHConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	_ = decode(r, &in)
	path := in.Path
	if path == "" {
		path = filepath.Join(home(), ".ssh", "config")
	}
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(home(), path[2:])
	}
	b, err := os.ReadFile(path)
	if err != nil {
		writeErr(w, 400, "读取 ssh config 失败: "+err.Error())
		return
	}
	blocks := parseSSHConfig(string(b))
	existing, _ := s.DB.Hosts()
	have := map[string]bool{}
	for _, h := range existing {
		have[strings.ToLower(h.Name)] = true
	}
	var created []store.HostView
	for _, b := range blocks {
		if have[strings.ToLower(b.Alias)] {
			continue
		}
		h := store.Host{
			ID: util.ID("host"), Name: b.Alias, Addr: b.Values["hostname"], Port: 22,
			Username: b.Values["user"], AuthType: "agent", Group: "导入",
			KeyPath: b.Values["identityfile"], Jump: b.Values["proxyjump"],
		}
		if h.Addr == "" {
			h.Addr = b.Alias
		}
		if h.Username == "" {
			h.Username = os.Getenv("USER")
		}
		if p, err := strconv.Atoi(b.Values["port"]); err == nil {
			h.Port = p
		}
		if h.AuthType == "agent" && h.KeyPath != "" {
			h.AuthType = "key"
		}
		if err := store.ValidateHost(&h); err != nil {
			continue
		}
		if err := s.DB.SaveHost(&h); err != nil {
			continue
		}
		have[strings.ToLower(h.Name)] = true
		created = append(created, s.view(h))
	}
	s.audit(r, "human", "hosts.import", "", fmt.Sprintf("%d hosts", len(created)), "")
	s.Hub.Publish("hosts_changed", map[string]any{"reason": "imported", "count": len(created)})
	writeJSON(w, 200, map[string]any{"created": created, "count": len(created)})
}

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// --- snippets ---

func (s *Server) listSnippets(w http.ResponseWriter, r *http.Request) {
	x, err := s.DB.Snippets()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, x)
}

func (s *Server) saveSnippet(w http.ResponseWriter, r *http.Request) {
	var in store.Snippet
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Command = strings.TrimSpace(in.Command)
	if in.Name == "" || in.Command == "" {
		writeErr(w, 400, "名称和命令不能为空")
		return
	}
	if in.ID == "" {
		in.ID = util.ID("snip")
	}
	if in.Risk == "" {
		in.Risk = string(policy.Classify(in.Command).Level)
	}
	if err := s.DB.SaveSnippet(&in); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, in)
}

func (s *Server) deleteSnippet(w http.ResponseWriter, r *http.Request) {
	x, err := s.DB.Snippets()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	id := r.PathValue("id")
	for _, sn := range x {
		if sn.ID == id && sn.Builtin {
			writeErr(w, 400, "内置片段不能删除")
			return
		}
	}
	if err := s.DB.DeleteSnippet(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) auditList(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := s.DB.AuditList(n)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

var _ = errors.New
var _ = json.Marshal
