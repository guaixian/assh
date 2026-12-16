package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/oulanxian/assh/internal/policy"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

type execInput struct {
	HostID         string `json:"hostId"`
	Host           string `json:"host"`
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	Approved       bool   `json:"approved"`
	ApprovalID     string `json:"approvalId"`
}

func (s *Server) readOnlyAll() bool {
	return s.DB.Setting("security.readonly_all") == "true"
}

// approvalMode is the reader's standing choice for write commands: ask every
// time, or accept them up front and keep the audit trail.
func (s *Server) approvalMode() string {
	if s.DB.Setting("security.approvals") == "auto" {
		return "auto"
	}
	return "ask"
}

func (s *Server) autoApprove() bool { return s.approvalMode() == "auto" }

// guardCommand applies the global and per-host read-only policy.
func (s *Server) guardCommand(h store.Host, command string) (policy.Verdict, error) {
	v := policy.Classify(command)
	if s.readOnlyAll() && !policy.AllowedOnReadOnly(v.Level) {
		return v, fmt.Errorf("全局只读模式已开启，仅允许只读诊断命令")
	}
	if h.ReadOnly && !policy.AllowedOnReadOnly(v.Level) {
		return v, fmt.Errorf("这台服务器处于只读模式，仅允许只读诊断命令")
	}
	return v, nil
}

func (s *Server) resolveHost(idOrName string) (store.Host, error) {
	if strings.TrimSpace(idOrName) == "" {
		return store.Host{}, fmt.Errorf("缺少 hostId")
	}
	if h, err := s.DB.Host(idOrName); err == nil {
		return h, nil
	}
	h, err := s.DB.HostByName(idOrName)
	if err != nil {
		return h, fmt.Errorf("找不到服务器 %q", idOrName)
	}
	return h, nil
}

func (s *Server) execCommand(w http.ResponseWriter, r *http.Request) {
	var in execInput
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	hostRef := in.HostID
	if hostRef == "" {
		hostRef = in.Host
	}
	h, err := s.resolveHost(hostRef)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	command := strings.TrimSpace(in.Command)
	if command == "" {
		writeErr(w, 400, "命令不能为空")
		return
	}
	verdict, err := s.guardCommand(h, command)
	if err != nil {
		_ = s.DB.SaveRun(&store.Run{ID: util.ID("run"), HostID: h.ID, HostName: h.Name, Command: command,
			Via: "web", Risk: string(verdict.Level), Actor: "human", Status: "denied",
			StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC()})
		writeErr(w, 403, err.Error())
		return
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	if policy.NeedsApproval(verdict.Level) {
		if s.autoApprove() {
			s.audit(r, "human", "approval.auto", h.ID, command, string(verdict.Level))
		} else {
			ap := &store.Approval{ID: util.ID("ap"), HostID: h.ID, HostName: h.Name, Command: command,
				Risk: string(verdict.Level), Reason: verdict.Reason, Actor: "human", Status: "pending"}
			_ = s.DB.SaveApproval(ap)
			s.PendingWeb.put(ap.ID, &execIntent{Host: h, Command: command, Timeout: timeout})
			s.audit(r, "human", "approval.requested", h.ID, command, string(verdict.Level))
			s.Hub.Publish("approval", ap)
			writeJSON(w, 202, map[string]any{"approval": ap, "risk": verdict.Level, "reason": verdict.Reason})
			return
		}
	}
	runID := s.execAsync(h, command, timeout, "web", "human", in.ApprovalID)
	writeJSON(w, 202, map[string]any{"runId": runID, "risk": verdict.Level, "reason": verdict.Reason})
}

func (s *Server) batchExec(w http.ResponseWriter, r *http.Request) {
	var in struct {
		HostIDs        []string `json:"hostIds"`
		Command        string   `json:"command"`
		TimeoutSeconds int      `json:"timeoutSeconds"`
		Approved       bool     `json:"approved"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	command := strings.TrimSpace(in.Command)
	if command == "" {
		writeErr(w, 400, "命令不能为空")
		return
	}
	if len(in.HostIDs) == 0 {
		writeErr(w, 400, "请选择至少一台服务器")
		return
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	type item struct {
		HostID string `json:"hostId"`
		RunID  string `json:"runId,omitempty"`
		Error  string `json:"error,omitempty"`
		Risk   string `json:"risk,omitempty"`
	}
	var out []item
	var pending []string
	for _, ref := range in.HostIDs {
		h, err := s.resolveHost(ref)
		if err != nil {
			out = append(out, item{HostID: ref, Error: err.Error()})
			continue
		}
		verdict, err := s.guardCommand(h, command)
		if err != nil {
			out = append(out, item{HostID: h.ID, Error: err.Error(), Risk: string(verdict.Level)})
			continue
		}
		if policy.NeedsApproval(verdict.Level) {
			if s.autoApprove() {
				s.audit(r, "human", "approval.auto", h.ID, command, string(verdict.Level))
			} else {
				ap := &store.Approval{ID: util.ID("ap"), HostID: h.ID, HostName: h.Name, Command: command,
					Risk: string(verdict.Level), Reason: fmt.Sprintf("[批量] %s", verdict.Reason), Actor: "human", Status: "pending"}
				_ = s.DB.SaveApproval(ap)
				s.PendingWeb.put(ap.ID, &execIntent{Host: h, Command: command, Timeout: timeout})
				s.Hub.Publish("approval", ap)
				pending = append(pending, ap.ID)
				out = append(out, item{HostID: h.ID, Error: "等待审批", Risk: string(verdict.Level)})
				continue
			}
		}
		id := s.execAsync(h, command, timeout, "web", "human", "")
		out = append(out, item{HostID: h.ID, RunID: id, Risk: string(verdict.Level)})
	}
	writeJSON(w, 202, map[string]any{"results": out, "pendingApprovals": pending})
}

// execAsync starts a run in the background and streams output over SSE.
func (s *Server) execAsync(h store.Host, command string, timeout time.Duration, via, actor, approvalID string) string {
	v := policy.Classify(command)
	run := &store.Run{ID: util.ID("run"), HostID: h.ID, HostName: h.Name, Command: command,
		Via: via, Risk: string(v.Level), Actor: actor, Status: "running",
		StartedAt: time.Now().UTC(), ApprovalID: approvalID}
	_ = s.DB.SaveRun(run)
	s.Hub.Publish("run_start", run)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout+15*time.Second)
		defer cancel()
		res, err := s.Mgr.Exec(ctx, h, command, timeout, func(stream, chunk string) {
			s.Hub.Publish("run_output", map[string]any{"runId": run.ID, "hostId": h.ID, "stream": stream, "chunk": chunk})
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
		_ = s.DB.SaveRun(run)
		if run.Status == "error" || run.Status == "timeout" {
			_ = s.DB.HostStatus(h.ID, "offline", 0)
		} else {
			_ = s.DB.HostStatus(h.ID, "online", run.DurationMS)
		}
		_ = s.DB.Audit(&store.AuditEntry{Actor: actor, Action: "run", HostID: h.ID, Detail: command, Risk: string(v.Level)})
		s.Hub.Publish("run_end", run)
		s.Hub.Publish("hosts_changed", map[string]any{"reason": "run", "id": h.ID})
	}()
	return run.ID
}

// --- runs ---

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	runs, total, err := s.DB.Runs(store.RunFilter{
		HostID: q.Get("hostId"), Query: q.Get("q"), Status: q.Get("status"), Via: q.Get("via"),
		Limit: limit, Offset: offset,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "total": total})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.DB.Run(r.PathValue("id"))
	if err != nil {
		writeErr(w, 404, "记录不存在")
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) deleteRun(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.DeleteRun(r.PathValue("id")); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- approvals ---

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Approvals(r.URL.Query().Get("status"), 200)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ap, err := s.DB.Approval(id)
	if err != nil {
		writeErr(w, 404, "审批不存在")
		return
	}
	if ap.Status != "pending" {
		writeErr(w, 409, "该审批已处理")
		return
	}
	if time.Since(ap.CreatedAt) > approvalTTL {
		_, _ = s.DB.DecideApproval(id, "expired", "")
		s.PendingWeb.take(id)
		s.Gate.decide(id, false)
		writeErr(w, 410, "该审批已过期，请重新发起")
		return
	}
	// Browser-initiated commands: re-resolve the host and re-run the
	// read-only guard at approval time. The host may have been switched
	// to read-only, edited or deleted since the approval was created;
	// the stale snapshot must not execute.
	intent, hasIntent := s.PendingWeb.peek(id)
	if hasIntent {
		fresh, err := s.DB.Host(intent.Host.ID)
		if err != nil {
			writeErr(w, 410, "目标主机已不存在")
			return
		}
		if _, err := s.guardCommand(fresh, intent.Command); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		intent.Host = fresh
	} else if !s.Gate.hasWaiter(id) {
		// Nobody is waiting and no intent survives (e.g. after a restart):
		// approving would be a fake success.
		_, _ = s.DB.DecideApproval(id, "expired", "")
		writeErr(w, 410, "该审批已失效，请重新发起")
		return
	}
	won, err := s.DB.DecideApproval(id, "approved", "")
	if err != nil || !won {
		writeErr(w, 409, "该审批已处理")
		return
	}
	s.audit(r, "human", "approval.approve", ap.HostID, ap.Command, ap.Risk)
	s.Hub.Publish("approval_decided", map[string]any{"id": id, "status": "approved"})
	if s.Gate.decide(id, true) {
		writeJSON(w, 200, map[string]any{"ok": true, "mode": "ai"})
		return
	}
	if in, ok := s.PendingWeb.take(id); ok {
		runID := s.execAsync(in.Host, in.Command, in.Timeout, "web", "human", id)
		_ = s.DB.SetApprovalRunID(id, runID)
		writeJSON(w, 200, map[string]any{"ok": true, "runId": runID})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) deny(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ap, err := s.DB.Approval(id)
	if err != nil {
		writeErr(w, 404, "审批不存在")
		return
	}
	if ap.Status != "pending" {
		writeErr(w, 409, "该审批已处理")
		return
	}
	won, err := s.DB.DecideApproval(id, "denied", "")
	if err != nil || !won {
		writeErr(w, 409, "该审批已处理")
		return
	}
	s.PendingWeb.take(id)
	s.audit(r, "human", "approval.deny", ap.HostID, ap.Command, ap.Risk)
	s.Hub.Publish("approval_decided", map[string]any{"id": id, "status": "denied"})
	s.Gate.decide(id, false)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ApprovalForAI is wired into the AI engine so a chat tool call blocks until
// the browser approves or denies.
func (s *Server) approvalForAI(ctx context.Context, a *store.Approval) (bool, error) {
	return s.Gate.wait(ctx, a.ID, 5*time.Minute)
}

var _ = os.Getenv
