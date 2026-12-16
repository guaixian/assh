package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

type termSession struct {
	ID        string
	Host      store.Host
	Cols      int
	Rows      int
	CreatedAt time.Time
}

func (s *Server) openTerminal(w http.ResponseWriter, r *http.Request) {
	h, err := s.hostByPath(r)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	if s.readOnlyAll() || h.ReadOnly {
		writeErr(w, 403, "只读模式下不能打开终端")
		return
	}
	var in struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	_ = decode(r, &in)
	if in.Cols <= 0 {
		in.Cols = 120
	}
	if in.Rows <= 0 {
		in.Rows = 32
	}
	id := util.ID("term")
	s.termMu.Lock()
	s.terminals[id] = &termSession{ID: id, Host: h, Cols: in.Cols, Rows: in.Rows, CreatedAt: time.Now()}
	// Sessions are single-use and short-lived; a stale entry is harmless but
	// sweep old ones so the map cannot grow without bound.
	if len(s.terminals) > 64 {
		for k, t := range s.terminals {
			if time.Since(t.CreatedAt) > 10*time.Minute {
				delete(s.terminals, k)
			}
		}
	}
	s.termMu.Unlock()
	writeJSON(w, 200, map[string]any{"sessionId": id, "host": h.Name})
}

type termMsg struct {
	Type string `json:"type"` // data | resize | ping
	Data string `json:"data,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}

func (s *Server) terminalWS(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("id")
	s.termMu.Lock()
	ts, ok := s.terminals[sid]
	if ok {
		delete(s.terminals, sid)
	}
	s.termMu.Unlock()
	if !ok || time.Since(ts.CreatedAt) > 10*time.Minute {
		writeErr(w, 404, "终端会话不存在或已过期")
		return
	}
	// Revalidate against current host state: it may have been made
	// read-only, re-credentialed or deleted since the session opened.
	fresh, err := s.DB.Host(ts.Host.ID)
	if err != nil {
		writeErr(w, 404, "主机已不存在")
		return
	}
	if s.readOnlyAll() || fresh.ReadOnly {
		writeErr(w, 403, "只读模式下不能打开终端")
		return
	}
	ts.Host = fresh
	// Only the assh origin itself may open the shell socket.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: []string{r.Host},
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")
	conn.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	term, err := s.Mgr.OpenTerminal(ctx, ts.Host, ts.Cols, ts.Rows)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, mustJSON(termMsg{Type: "error", Data: err.Error()}))
		return
	}
	defer term.Close()
	s.audit(r, "human", "terminal.open", ts.Host.ID, ts.Host.Name, "")
	s.Hub.Publish("terminal", map[string]any{"hostId": ts.Host.ID, "host": ts.Host.Name, "state": "open"})

	// SSH -> browser
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				if werr := conn.Write(ctx, websocket.MessageText, mustJSON(termMsg{Type: "data", Data: string(buf[:n])})); werr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				_ = conn.Write(ctx, websocket.MessageText, mustJSON(termMsg{Type: "exit"}))
				cancel()
				return
			}
		}
	}()

	// browser -> SSH
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		var m termMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "data":
			if _, err := term.Write([]byte(m.Data)); err != nil {
				cancel()
				return
			}
		case "resize":
			if m.Cols > 0 && m.Rows > 0 {
				_ = term.Resize(m.Cols, m.Rows)
			}
		case "ping":
			_ = conn.Write(ctx, websocket.MessageText, mustJSON(termMsg{Type: "pong"}))
		}
	}
	s.Hub.Publish("terminal", map[string]any{"hostId": ts.Host.ID, "host": ts.Host.Name, "state": "closed"})
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
