package server

import (
	"encoding/json"
	"net/http"

	"github.com/oulanxian/assh/internal/redact"
)

func (s *Server) getMasking(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"options":   s.Redact.Options(),
		"masked":    s.Redact.Count(),
		"enabled":   s.DB.Setting("mask.enabled") != "false",
		"recent":    s.maskEvents(),
		"rulesHelp": "占位符在本地加密保存，恢复只发生在这台机器上。",
	})
}

func (s *Server) saveMasking(w http.ResponseWriter, r *http.Request) {
	var o redact.Options
	if err := decode(r, &o); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if err := s.Redact.SetOptions(o); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	b, _ := json.Marshal(o)
	_ = s.DB.SetSettings(map[string]string{
		"mask.options": string(b),
		"mask.enabled": boolStr(o.Enabled),
	})
	s.audit(r, "human", "masking.update", "", "options", "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "masking"})
	writeJSON(w, 200, map[string]any{"ok": true, "options": o})
}

func (s *Server) previewMasking(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	res := s.Redact.PreviewOnly(in.Text)
	writeJSON(w, 200, res)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"readOnlyAll":  s.readOnlyAll(),
		"approvalMode": s.approvalMode(),
		"maskEnabled":  s.DB.Setting("mask.enabled") != "false",
		"version":      s.Version,
		"dataDir":      s.dataDir(),
		"authRequired": !s.NoAuth,
		"maskedCount":  s.Redact.Count(),
		"baseUrl":      s.baseURLHint(),
		"hasToken":     s.Token != "",
	})
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ReadOnlyAll  *bool   `json:"readOnlyAll"`
		ApprovalMode *string `json:"approvalMode"`
		MaskEnabled  *bool   `json:"maskEnabled"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	m := map[string]string{}
	if in.ReadOnlyAll != nil {
		m["security.readonly_all"] = boolStr(*in.ReadOnlyAll)
	}
	if in.ApprovalMode != nil {
		v := *in.ApprovalMode
		if v != "ask" && v != "auto" {
			writeErr(w, 400, "未知审批模式")
			return
		}
		m["security.approvals"] = v
	}
	if in.MaskEnabled != nil {
		m["mask.enabled"] = boolStr(*in.MaskEnabled)
		o := s.Redact.Options()
		o.Enabled = *in.MaskEnabled
		_ = s.Redact.SetOptions(o)
		if b, err := json.Marshal(o); err == nil {
			m["mask.options"] = string(b)
		}
	}
	if err := s.DB.SetSettings(m); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "human", "settings.update", "", "settings", "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "security"})
	writeJSON(w, 200, map[string]any{"ok": true, "approvalMode": s.approvalMode()})
}
