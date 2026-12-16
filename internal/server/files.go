package server

import (
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/oulanxian/assh/internal/sshmgr"
)

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	files, err := s.Mgr.ListDir(r.Context(), h, r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, files)
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	max, _ := strconv.ParseInt(r.URL.Query().Get("max"), 10, 64)
	if max <= 0 || max > 4<<20 {
		max = 512 << 10
	}
	b, err := s.Mgr.ReadFile(r.Context(), h, r.URL.Query().Get("path"), max)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"path": r.URL.Query().Get("path"), "content": string(b), "size": len(b)})
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		writeErr(w, 400, "path 不能为空")
		return
	}
	rc, size, err := s.Mgr.Download(r.Context(), h, path)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	defer rc.Close()
	name := filepath.Base(path)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+url.PathEscape(name)+"\"")
	w.Header().Set("Content-Type", "application/octet-stream")
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	_, _ = io.Copy(w, rc)
	s.audit(r, "human", "file.download", h.ID, path, "")
}

func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	if s.readOnlyAll() || h.ReadOnly {
		writeErr(w, 403, "只读模式下不能上传文件")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, 400, "上传解析失败: "+err.Error())
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "缺少文件")
		return
	}
	defer f.Close()
	defer r.MultipartForm.RemoveAll()
	dir := r.FormValue("path")
	if dir == "" {
		dir = "."
	}
	target := strings.TrimRight(dir, "/") + "/" + filepath.Base(hdr.Filename)
	n, err := s.Mgr.WriteFile(r.Context(), h, target, f)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "file.upload", h.ID, target, "")
	s.Hub.Publish("files_changed", map[string]any{"hostId": h.ID, "path": dir})
	writeJSON(w, 200, map[string]any{"ok": true, "path": target, "size": n})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	if s.readOnlyAll() || h.ReadOnly {
		writeErr(w, 403, "只读模式下不能创建目录")
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		writeErr(w, 400, "path 不能为空")
		return
	}
	if err := s.Mgr.Mkdir(r.Context(), h, in.Path); err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "file.mkdir", h.ID, in.Path, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) renameFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	if s.readOnlyAll() || h.ReadOnly {
		writeErr(w, 403, "只读模式下不能重命名文件")
		return
	}
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decode(r, &in); err != nil || in.From == "" || in.To == "" {
		writeErr(w, 400, "from/to 不能为空")
		return
	}
	if err := s.Mgr.Rename(r.Context(), h, in.From, in.To); err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "file.rename", h.ID, in.From+" -> "+in.To, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	var in struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := decode(r, &in); err != nil || in.Path == "" {
		writeErr(w, 400, "path 不能为空")
		return
	}
	if strings.TrimRight(in.Path, "/") == "" || in.Path == "/" {
		writeErr(w, 400, "拒绝删除根目录")
		return
	}
	if s.readOnlyAll() || h.ReadOnly {
		writeErr(w, 403, "只读模式下不能删除文件")
		return
	}
	if err := s.Mgr.Remove(r.Context(), h, in.Path, in.Recursive); err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "human", "file.delete", h.ID, in.Path, "destructive")
	writeJSON(w, 200, map[string]any{"ok": true})
}

var _ = time.Now
var _ sshmgr.FileInfo
