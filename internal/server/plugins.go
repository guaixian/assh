package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/oulanxian/assh/internal/plugin"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) {
	list := s.Plugins.Discover()
	for _, mf := range list {
		mf.Enabled = s.DB.PluginEnabled(mf.ID, true)
	}
	writeJSON(w, 200, map[string]any{
		"plugins":  list,
		"dir":      s.Plugins.Dir(),
		"recipes":  plugin.BuiltinRecipes(),
		"protocol": "newline-delimited JSON-RPC over stdio",
	})
}

func (s *Server) togglePlugin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	mf, ok := s.Plugins.Get(id)
	if !ok {
		writeErr(w, 404, "插件不存在")
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.DB.SetPluginEnabled(mf.ID, in.Enabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.audit(r, "human", "plugin.toggle", "", mf.ID+" -> "+boolStr(in.Enabled), "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "plugins"})
	writeJSON(w, 200, map[string]any{"ok": true, "id": mf.ID, "enabled": in.Enabled})
}

func (s *Server) callPlugin(w http.ResponseWriter, r *http.Request) {
	mf, ok := s.Plugins.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "插件不存在")
		return
	}
	if mf.Error != "" {
		writeErr(w, 502, mf.Error)
		return
	}
	if !s.DB.PluginEnabled(mf.ID, true) {
		writeErr(w, 403, "插件已停用")
		return
	}
	var in struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	risk := pluginToolRisk(mf, in.Tool)
	if risk == "" {
		writeErr(w, 404, "插件没有这个工具")
		return
	}
	if risk != "safe" && s.readOnlyAll() {
		writeErr(w, 403, "全局只读模式已开启，不能执行非只读插件工具")
		return
	}
	// A plugin tool that declares a write or destructive risk gets the same
	// human approval as a shell command. The HTTP call stays open until the
	// browser approves or the wait times out.
	if risk != "safe" && !s.autoApprove() {
		ap := &store.Approval{
			ID: util.ID("ap"), HostName: "插件 " + mf.Name,
			Command: "plugin " + mf.ID + "." + in.Tool + " " + mustJSONString(in.Arguments),
			Risk:    risk, Reason: "插件工具声明为 " + risk + "，需要人工确认", Actor: "human", Status: "pending",
		}
		_ = s.DB.SaveApproval(ap)
		s.audit(r, "human", "approval.requested", "", ap.Command, risk)
		s.Hub.Publish("approval", ap)
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
		defer cancel()
		ok, err := s.Gate.wait(ctx, ap.ID, 4*time.Minute)
		if err != nil || !ok {
			if err != nil {
				_, _ = s.DB.DecideApproval(ap.ID, "denied", "")
			}
			writeErr(w, 403, "插件工具未获批准")
			return
		}
	} else if risk != "safe" {
		s.audit(r, "human", "approval.auto", "", "plugin "+mf.ID+"."+in.Tool, risk)
	}
	res, err := s.Plugins.Call(r.Context(), mf, in.Tool, in.Arguments, nil)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "plugin.call", "", mf.ID+"."+in.Tool, risk)
	writeJSON(w, 200, res)
}

func pluginToolRisk(mf *plugin.Manifest, tool string) string {
	for _, t := range mf.Tools {
		if t.Name != tool {
			continue
		}
		r := strings.ToLower(strings.TrimSpace(t.Risk))
		switch r {
		case "destructive", "caution", "safe":
			return r
		case "write", "change", "danger":
			return "caution"
		case "":
			return "safe"
		default:
			return "caution"
		}
	}
	return ""
}

func mustJSONString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// --- market ---

func (s *Server) pluginMarket(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	installed := map[string]string{}
	for _, mf := range s.Plugins.Discover() {
		installed[mf.ID] = mf.Version
	}
	out := map[string]any{"installed": installed}
	if idx, err := s.Plugins.FetchIndex(r.Context(), ""); err != nil {
		out["indexError"] = err.Error()
		out["index"] = []any{}
	} else {
		entries := []plugin.IndexEntry{}
		for _, e := range idx.Plugins {
			e.Installed = installed[e.ID]
			if q == "" || strings.Contains(strings.ToLower(e.Name+" "+e.ID+" "+e.Description+" "+strings.Join(e.Tags, " ")), q) {
				entries = append(entries, e)
			}
		}
		out["index"] = entries
	}
	if gh, err := s.Plugins.SearchGitHub(r.Context(), q); err != nil {
		out["githubError"] = err.Error()
		out["github"] = []any{}
	} else {
		for i := range gh {
			gh[i].Installed = installed[gh[i].ID]
		}
		out["github"] = gh
	}
	writeJSON(w, 200, out)
}

type pluginSourceIn struct {
	Source string         `json:"source"`
	Entry  *plugin.Source `json:"entry"`
}

func (in pluginSourceIn) resolve() (plugin.Source, error) {
	if in.Entry != nil && in.Entry.Repo != "" {
		return *in.Entry, nil
	}
	return plugin.ParseSource(in.Source)
}

func (s *Server) previewPlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginSourceIn
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	src, err := in.resolve()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	mf, err := s.Plugins.Preview(r.Context(), src)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, mf)
}

func (s *Server) installPlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginSourceIn
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	src, err := in.resolve()
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	mf, err := s.Plugins.Install(r.Context(), src)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	// Pure-data packs enable immediately; process plugins start disabled
	// until the user reviews and enables them.
	enabled := mf.Type != "tool"
	_ = s.DB.SetPluginEnabled(mf.ID, enabled)
	mf.Enabled = enabled
	s.audit(r, "human", "plugin.install", "", mf.ID+" v"+mf.Version+" from "+src.String(), "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "plugins"})
	writeJSON(w, 200, mf)
}

func (s *Server) uninstallPlugin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.Plugins.Uninstall(id); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.audit(r, "human", "plugin.uninstall", "", id, "")
	s.Hub.Publish("settings_changed", map[string]any{"section": "plugins"})
	writeJSON(w, 200, map[string]any{"ok": true, "id": id})
}
