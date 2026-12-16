package server

import (
	"net/http"
	"os"
	"time"

	"github.com/oulanxian/assh/internal/update"
)

func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	chk := &update.Checker{}
	writeJSON(w, 200, chk.Check(r.Context(), s.Version))
}

func (s *Server) applyUpdate(w http.ResponseWriter, r *http.Request) {
	chk := &update.Checker{}
	st := chk.Check(r.Context(), s.Version)
	if st.Error != "" {
		writeErr(w, 502, "检查更新失败: "+st.Error)
		return
	}
	if !st.Available {
		writeJSON(w, 200, map[string]any{"ok": true, "updated": false, "version": s.Version})
		return
	}
	exe, err := os.Executable()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := chk.Apply(r.Context(), st.Latest, exe); err != nil {
		writeErr(w, 502, "更新失败: "+err.Error())
		return
	}
	s.audit(r, "human", "update.apply", "", s.Version+" -> "+st.Latest.Version, "")
	writeJSON(w, 200, map[string]any{"ok": true, "updated": true, "version": st.Latest.Version, "restarting": true})
	// Give the response a moment to flush, then relaunch the new kernel:
	// the daemon supervisor restarts us, or we re-exec in place.
	go func() {
		time.Sleep(400 * time.Millisecond)
		update.Restart()
	}()
}
