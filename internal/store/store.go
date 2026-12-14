package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS hosts (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, addr TEXT NOT NULL, port INTEGER NOT NULL DEFAULT 22,
  username TEXT NOT NULL, auth_type TEXT NOT NULL DEFAULT 'password',
  password_enc TEXT DEFAULT '', key_path TEXT DEFAULT '', key_pass_enc TEXT DEFAULT '',
  agent_sock TEXT DEFAULT '', jump TEXT DEFAULT '', group_name TEXT DEFAULT '', tags TEXT DEFAULT '[]',
  note TEXT DEFAULT '', read_only INTEGER DEFAULT 0, host_key TEXT DEFAULT '',
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, last_seen TEXT DEFAULT '', last_latency_ms INTEGER DEFAULT 0,
  last_status TEXT DEFAULT ''
);
CREATE TABLE IF NOT EXISTS runs (
  id TEXT PRIMARY KEY, host_id TEXT NOT NULL, host_name TEXT NOT NULL, command TEXT NOT NULL,
  cwd TEXT DEFAULT '', via TEXT NOT NULL, risk TEXT NOT NULL, actor TEXT NOT NULL, status TEXT NOT NULL,
  exit_code INTEGER DEFAULT 0, stdout TEXT DEFAULT '', stderr TEXT DEFAULT '', truncated INTEGER DEFAULT 0,
  duration_ms INTEGER DEFAULT 0, started_at TEXT NOT NULL, finished_at TEXT DEFAULT '',
  approval_id TEXT DEFAULT '', redacted INTEGER DEFAULT 0
);
CREATE INDEX IF NOT EXISTS runs_host_time ON runs(host_id, started_at DESC);
CREATE INDEX IF NOT EXISTS runs_time ON runs(started_at DESC);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS chat_sessions (id TEXT PRIMARY KEY, title TEXT, created_at TEXT, updated_at TEXT);
CREATE TABLE IF NOT EXISTS chat_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL,
  tool_json TEXT DEFAULT '', meta_json TEXT DEFAULT '', created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_msgs ON chat_messages(session_id, id);
CREATE TABLE IF NOT EXISTS approvals (
  id TEXT PRIMARY KEY, host_id TEXT, host_name TEXT, command TEXT, risk TEXT, reason TEXT, actor TEXT,
  status TEXT NOT NULL, run_id TEXT DEFAULT '', created_at TEXT NOT NULL, decided_at TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS approvals_status ON approvals(status, created_at DESC);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, actor TEXT, action TEXT, host_id TEXT DEFAULT '',
  detail TEXT, risk TEXT DEFAULT '', ip TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_time ON audit(at DESC);
CREATE TABLE IF NOT EXISTS redactions (
  placeholder TEXT PRIMARY KEY, enc_value TEXT NOT NULL, kind TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mask_events (
  id TEXT PRIMARY KEY, at TEXT NOT NULL, route TEXT DEFAULT '', model TEXT DEFAULT '',
  count INTEGER DEFAULT 0, kinds TEXT DEFAULT '[]', hits TEXT DEFAULT '[]', sample TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS mask_events_time ON mask_events(at DESC);
CREATE TABLE IF NOT EXISTS plugins (
  id TEXT PRIMARY KEY, enabled INTEGER DEFAULT 1, settings TEXT DEFAULT '{}', updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS snippets (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, command TEXT NOT NULL, description TEXT DEFAULT '',
  risk TEXT DEFAULT 'caution', builtin INTEGER DEFAULT 0, created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS schedules (
  id TEXT PRIMARY KEY, name TEXT, host_ids TEXT, command TEXT, every_minutes INTEGER, enabled INTEGER DEFAULT 1,
  last_run TEXT DEFAULT '', next_run TEXT DEFAULT '', created_at TEXT NOT NULL
);
`)
	return err
}

func now() time.Time { return time.Now().UTC() }
func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func parseTime(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}

func scanHost(sc interface{ Scan(...any) error }) (Host, error) {
	var h Host
	var tags, ca, ua, ls string
	var ro int
	err := sc.Scan(&h.ID, &h.Name, &h.Addr, &h.Port, &h.Username, &h.AuthType,
		&h.PasswordEnc, &h.KeyPath, &h.KeyPassEnc, &h.AgentSock, &h.Jump, &h.Group, &tags,
		&h.Note, &ro, &h.HostKey, &ca, &ua, &ls, &h.LastLatency, &h.LastStatus)
	if err != nil {
		return h, err
	}
	h.ReadOnly = ro != 0
	_ = json.Unmarshal([]byte(tags), &h.Tags)
	h.CreatedAt, h.UpdatedAt, h.LastSeen = parseTime(ca), parseTime(ua), parseTime(ls)
	return h, nil
}

const hostCols = `id,name,addr,port,username,auth_type,password_enc,key_path,key_pass_enc,agent_sock,jump,group_name,tags,note,read_only,host_key,created_at,updated_at,last_seen,last_latency_ms,last_status`

func (s *Store) Hosts() ([]Host, error) {
	rows, err := s.db.Query(`SELECT ` + hostCols + ` FROM hosts ORDER BY group_name, name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) Host(id string) (Host, error) {
	row := s.db.QueryRow(`SELECT `+hostCols+` FROM hosts WHERE id=?`, id)
	h, err := scanHost(row)
	return h, err
}

func (s *Store) HostByName(name string) (Host, error) {
	row := s.db.QueryRow(`SELECT `+hostCols+` FROM hosts WHERE lower(name)=lower(?) OR lower(addr)=lower(?) LIMIT 1`, name, name)
	h, err := scanHost(row)
	return h, err
}

func (s *Store) SaveHost(h *Host) error {
	// Host names are lookup keys (CLI, AI tools, jump references). A second
	// host with the same name — or a name colliding with another host's
	// address — makes name resolution ambiguous and can send a command to
	// the wrong machine, so refuse it here for every entry point.
	var clash int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM hosts WHERE id<>? AND (lower(name)=lower(?) OR lower(addr)=lower(?) OR lower(name)=lower(?))`,
		h.ID, h.Name, h.Name, h.Addr).Scan(&clash)
	if err == nil && clash > 0 {
		return fmt.Errorf("已存在同名或同地址的主机 %q，请换一个名称", h.Name)
	}
	tags, _ := json.Marshal(h.Tags)
	if h.Port == 0 {
		h.Port = 22
	}
	if h.AuthType == "" {
		h.AuthType = "password"
	}
	nowt := now()
	if h.CreatedAt.IsZero() {
		h.CreatedAt = nowt
	}
	h.UpdatedAt = nowt
	_, err = s.db.Exec(`INSERT INTO hosts (`+hostCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET
 name=excluded.name, addr=excluded.addr, port=excluded.port, username=excluded.username,
 auth_type=excluded.auth_type, password_enc=excluded.password_enc, key_path=excluded.key_path,
 key_pass_enc=excluded.key_pass_enc, agent_sock=excluded.agent_sock, jump=excluded.jump,
 group_name=excluded.group_name, tags=excluded.tags, note=excluded.note, read_only=excluded.read_only,
 host_key=CASE WHEN excluded.host_key<>'' THEN excluded.host_key ELSE hosts.host_key END,
 updated_at=excluded.updated_at,
 last_seen=CASE WHEN excluded.last_seen<>'' THEN excluded.last_seen ELSE hosts.last_seen END,
 last_latency_ms=CASE WHEN excluded.last_latency_ms<>0 THEN excluded.last_latency_ms ELSE hosts.last_latency_ms END,
 last_status=CASE WHEN excluded.last_status<>'' THEN excluded.last_status ELSE hosts.last_status END`,
		h.ID, h.Name, h.Addr, h.Port, h.Username, h.AuthType, h.PasswordEnc, h.KeyPath, h.KeyPassEnc,
		h.AgentSock, h.Jump, h.Group, string(tags), h.Note, b2i(h.ReadOnly), h.HostKey,
		ts(h.CreatedAt), ts(h.UpdatedAt), ts(h.LastSeen), h.LastLatency, h.LastStatus)
	return err
}

func (s *Store) DeleteHost(id string) error {
	_, err := s.db.Exec(`DELETE FROM hosts WHERE id=?`, id)
	return err
}

func (s *Store) HostStatus(id, status string, latency int64) error {
	_, err := s.db.Exec(`UPDATE hosts SET last_status=?, last_latency_ms=?, last_seen=? WHERE id=?`,
		status, latency, ts(now()), id)
	return err
}

func (s *Store) SaveRun(r *Run) error {
	if r.StartedAt.IsZero() {
		r.StartedAt = now()
	}
	_, err := s.db.Exec(`INSERT INTO runs (id,host_id,host_name,command,cwd,via,risk,actor,status,exit_code,stdout,stderr,truncated,duration_ms,started_at,finished_at,approval_id,redacted)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET status=excluded.status, exit_code=excluded.exit_code, stdout=excluded.stdout,
 stderr=excluded.stderr, truncated=excluded.truncated, duration_ms=excluded.duration_ms,
 finished_at=excluded.finished_at, redacted=excluded.redacted`,
		r.ID, r.HostID, r.HostName, r.Command, r.Cwd, r.Via, r.Risk, r.Actor, r.Status, r.ExitCode,
		r.Stdout, r.Stderr, b2i(r.Truncated), r.DurationMS, ts(r.StartedAt), ts(r.FinishedAt), r.ApprovalID, r.Redacted)
	return err
}

func scanRun(sc interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var st, ft string
	var tr int
	err := sc.Scan(&r.ID, &r.HostID, &r.HostName, &r.Command, &r.Cwd, &r.Via, &r.Risk, &r.Actor, &r.Status,
		&r.ExitCode, &r.Stdout, &r.Stderr, &tr, &r.DurationMS, &st, &ft, &r.ApprovalID, &r.Redacted)
	r.Truncated = tr != 0
	r.StartedAt, r.FinishedAt = parseTime(st), parseTime(ft)
	return r, err
}

const runCols = `id,host_id,host_name,command,cwd,via,risk,actor,status,exit_code,stdout,stderr,truncated,duration_ms,started_at,finished_at,approval_id,redacted`

type RunFilter struct {
	HostID string
	Query  string
	Status string
	Via    string
	Limit  int
	Offset int
}

func (s *Store) Runs(f RunFilter) ([]Run, int, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	where, args := []string{"1=1"}, []any{}
	if f.HostID != "" {
		where = append(where, "host_id=?")
		args = append(args, f.HostID)
	}
	if f.Status != "" {
		where = append(where, "status=?")
		args = append(args, f.Status)
	}
	if f.Via != "" {
		where = append(where, "via=?")
		args = append(args, f.Via)
	}
	if f.Query != "" {
		where = append(where, "(command LIKE ? OR stdout LIKE ? OR stderr LIKE ? OR host_name LIKE ?)")
		q := "%" + f.Query + "%"
		args = append(args, q, q, q, q)
	}
	var total int
	_ = s.db.QueryRow(`SELECT count(*) FROM runs WHERE `+strings.Join(where, " AND "), args...).Scan(&total)
	args = append(args, f.Limit, f.Offset)
	rows, err := s.db.Query(`SELECT `+runCols+` FROM runs WHERE `+strings.Join(where, " AND ")+` ORDER BY started_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s *Store) Run(id string) (Run, error) {
	return scanRun(s.db.QueryRow(`SELECT `+runCols+` FROM runs WHERE id=?`, id))
}

func (s *Store) DeleteRun(id string) error {
	_, err := s.db.Exec(`DELETE FROM runs WHERE id=?`, id)
	return err
}

func (s *Store) ClearRuns(before time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM runs WHERE started_at < ?`, ts(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) Settings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

func (s *Store) Setting(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) SetSettings(m map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range m {
		if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Audit(a *AuditEntry) error {
	if a.At.IsZero() {
		a.At = now()
	}
	_, err := s.db.Exec(`INSERT INTO audit(at,actor,action,host_id,detail,risk,ip) VALUES(?,?,?,?,?,?,?)`,
		ts(a.At), a.Actor, a.Action, a.HostID, a.Detail, a.Risk, a.IP)
	return err
}

func (s *Store) AuditList(limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT id,at,actor,action,host_id,detail,risk,ip FROM audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var a AuditEntry
		var at string
		if err := rows.Scan(&a.ID, &at, &a.Actor, &a.Action, &a.HostID, &a.Detail, &a.Risk, &a.IP); err != nil {
			return nil, err
		}
		a.At = parseTime(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- approvals ---

func (s *Store) SaveApproval(a *Approval) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now()
	}
	_, err := s.db.Exec(`INSERT INTO approvals(id,host_id,host_name,command,risk,reason,actor,status,run_id,created_at,decided_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET status=excluded.status, run_id=excluded.run_id, decided_at=excluded.decided_at`,
		a.ID, a.HostID, a.HostName, a.Command, a.Risk, a.Reason, a.Actor, a.Status, a.RunID, ts(a.CreatedAt), ts(a.DecidedAt))
	return err
}

func scanApproval(sc interface{ Scan(...any) error }) (Approval, error) {
	var a Approval
	var ca, da string
	err := sc.Scan(&a.ID, &a.HostID, &a.HostName, &a.Command, &a.Risk, &a.Reason, &a.Actor, &a.Status, &a.RunID, &ca, &da)
	a.CreatedAt, a.DecidedAt = parseTime(ca), parseTime(da)
	return a, err
}

func (s *Store) Approval(id string) (Approval, error) {
	return scanApproval(s.db.QueryRow(`SELECT id,host_id,host_name,command,risk,reason,actor,status,run_id,created_at,decided_at FROM approvals WHERE id=?`, id))
}

func (s *Store) Approvals(status string, limit int) ([]Approval, error) {
	if limit <= 0 {
		limit = 100
	}
	var rows *sql.Rows
	var err error
	if status == "" {
		rows, err = s.db.Query(`SELECT id,host_id,host_name,command,risk,reason,actor,status,run_id,created_at,decided_at FROM approvals ORDER BY created_at DESC LIMIT ?`, limit)
	} else {
		rows, err = s.db.Query(`SELECT id,host_id,host_name,command,risk,reason,actor,status,run_id,created_at,decided_at FROM approvals WHERE status=? ORDER BY created_at DESC LIMIT ?`, status, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DecideApproval transitions a pending approval exactly once. It reports
// whether this caller won the transition; concurrent approve/deny races
// lose cleanly instead of overwriting each other.
func (s *Store) DecideApproval(id, status, runID string) (bool, error) {
	res, err := s.db.Exec(`UPDATE approvals SET status=?, run_id=?, decided_at=? WHERE id=? AND status='pending'`, status, runID, ts(now()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) SetApprovalRunID(id, runID string) error {
	_, err := s.db.Exec(`UPDATE approvals SET run_id=? WHERE id=?`, runID, id)
	return err
}

// --- chat ---

func (s *Store) ChatSessions() ([]ChatSession, error) {
	rows, err := s.db.Query(`SELECT id,title,created_at,updated_at FROM chat_sessions ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatSession{}
	for rows.Next() {
		var c ChatSession
		var ca, ua string
		if err := rows.Scan(&c.ID, &c.Title, &ca, &ua); err != nil {
			return nil, err
		}
		c.CreatedAt, c.UpdatedAt = parseTime(ca), parseTime(ua)
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnsureChatSession creates the session if missing without clobbering
// an existing title.
func (s *Store) EnsureChatSession(id, title string) error {
	_, err := s.db.Exec(`INSERT INTO chat_sessions(id,title,created_at,updated_at) VALUES(?,?,?,?)
ON CONFLICT(id) DO UPDATE SET updated_at=excluded.updated_at`, id, title, ts(now()), ts(now()))
	return err
}

func (s *Store) SaveChatSession(c *ChatSession) error {
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now()
	}
	c.UpdatedAt = now()
	_, err := s.db.Exec(`INSERT INTO chat_sessions(id,title,created_at,updated_at) VALUES(?,?,?,?)
ON CONFLICT(id) DO UPDATE SET title=excluded.title, updated_at=excluded.updated_at`, c.ID, c.Title, ts(c.CreatedAt), ts(c.UpdatedAt))
	return err
}

func (s *Store) DeleteChatSession(id string) error {
	_, _ = s.db.Exec(`DELETE FROM chat_messages WHERE session_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM chat_sessions WHERE id=?`, id)
	return err
}

func (s *Store) ChatMessages(sessionID string) ([]ChatMessage, error) {
	rows, err := s.db.Query(`SELECT id,session_id,role,content,tool_json,meta_json,created_at FROM chat_messages WHERE session_id=? ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatMessage{}
	for rows.Next() {
		var m ChatMessage
		var at string
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Content, &m.ToolJSON, &m.MetaJSON, &at); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTime(at)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) AddChatMessage(m *ChatMessage) error {
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now()
	}
	res, err := s.db.Exec(`INSERT INTO chat_messages(session_id,role,content,tool_json,meta_json,created_at) VALUES(?,?,?,?,?,?)`,
		m.SessionID, m.Role, m.Content, m.ToolJSON, m.MetaJSON, ts(m.CreatedAt))
	if err != nil {
		return err
	}
	m.ID, _ = res.LastInsertId()
	_, _ = s.db.Exec(`UPDATE chat_sessions SET updated_at=? WHERE id=?`, ts(now()), m.SessionID)
	return nil
}

// --- redaction map ---

func (s *Store) SaveRedaction(placeholder, encValue, kind string) error {
	_, err := s.db.Exec(`INSERT INTO redactions(placeholder,enc_value,kind,created_at) VALUES(?,?,?,?)
ON CONFLICT(placeholder) DO NOTHING`, placeholder, encValue, kind, ts(now()))
	return err
}

func (s *Store) DeleteRedaction(placeholder string) error {
	_, err := s.db.Exec(`DELETE FROM redactions WHERE placeholder=?`, placeholder)
	return err
}

func (s *Store) RedactionValue(placeholder string) (string, bool, error) {
	var enc string
	err := s.db.QueryRow(`SELECT enc_value FROM redactions WHERE placeholder=?`, placeholder).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return enc, true, nil
}

func (s *Store) RedactionCount() int {
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM redactions`).Scan(&n)
	return n
}

func (s *Store) ClearRedactions() error {
	_, err := s.db.Exec(`DELETE FROM redactions`)
	return err
}

// --- masking history ---

// SaveMaskEvent stores one masked-request record and keeps the history
// bounded to the last 90 days (and at most 2000 rows).
func (s *Store) SaveMaskEvent(ev MaskEvent) error {
	kinds, _ := json.Marshal(ev.Kinds)
	hits, _ := json.Marshal(ev.Hits)
	if len(ev.Kinds) == 0 {
		kinds = []byte("[]")
	}
	if len(ev.Hits) == 0 {
		hits = []byte("[]")
	}
	_, err := s.db.Exec(`INSERT INTO mask_events(id,at,route,model,count,kinds,hits,sample) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO NOTHING`, ev.ID, ts(ev.At), ev.Route, ev.Model, ev.Count, string(kinds), string(hits), ev.Sample)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM mask_events WHERE at < ?`, ts(now().AddDate(0, 0, -90)))
	_, _ = s.db.Exec(`DELETE FROM mask_events WHERE id NOT IN (SELECT id FROM mask_events ORDER BY at DESC LIMIT 2000)`)
	return nil
}

// MaskEvents returns the newest masking records first.
func (s *Store) MaskEvents(limit int) ([]MaskEvent, error) {
	if limit <= 0 || limit > 2000 {
		limit = 120
	}
	rows, err := s.db.Query(`SELECT id,at,route,model,count,kinds,hits,sample FROM mask_events ORDER BY at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MaskEvent{}
	for rows.Next() {
		var (
			ev                  MaskEvent
			at, kinds, hits, sa string
		)
		if err := rows.Scan(&ev.ID, &at, &ev.Route, &ev.Model, &ev.Count, &kinds, &hits, &sa); err != nil {
			return nil, err
		}
		ev.At, ev.Sample = parseTime(at), sa
		_ = json.Unmarshal([]byte(kinds), &ev.Kinds)
		_ = json.Unmarshal([]byte(hits), &ev.Hits)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// --- plugins ---

func (s *Store) PluginEnabled(id string, def bool) bool {
	var v int
	err := s.db.QueryRow(`SELECT enabled FROM plugins WHERE id=?`, id).Scan(&v)
	if err != nil {
		return def
	}
	return v != 0
}

func (s *Store) SetPluginEnabled(id string, enabled bool) error {
	_, err := s.db.Exec(`INSERT INTO plugins(id,enabled,settings,updated_at) VALUES(?,?,'{}',?)
ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, updated_at=excluded.updated_at`, id, b2i(enabled), ts(now()))
	return err
}

// --- snippets ---

type Snippet struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Command     string    `json:"command"`
	Description string    `json:"description"`
	Risk        string    `json:"risk"`
	Builtin     bool      `json:"builtin"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (s *Store) Snippets() ([]Snippet, error) {
	rows, err := s.db.Query(`SELECT id,name,command,description,risk,builtin,created_at FROM snippets ORDER BY builtin DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snippet{}
	for rows.Next() {
		var x Snippet
		var bi int
		var ca string
		if err := rows.Scan(&x.ID, &x.Name, &x.Command, &x.Description, &x.Risk, &bi, &ca); err != nil {
			return nil, err
		}
		x.Builtin, x.CreatedAt = bi != 0, parseTime(ca)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SaveSnippet(x *Snippet) error {
	if x.CreatedAt.IsZero() {
		x.CreatedAt = now()
	}
	_, err := s.db.Exec(`INSERT INTO snippets(id,name,command,description,risk,builtin,created_at) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, command=excluded.command, description=excluded.description, risk=excluded.risk`,
		x.ID, x.Name, x.Command, x.Description, x.Risk, b2i(x.Builtin), ts(x.CreatedAt))
	return err
}

func (s *Store) DeleteSnippet(id string) error {
	_, err := s.db.Exec(`DELETE FROM snippets WHERE id=?`, id)
	return err
}

func (s *Store) Stats() (Stats, error) {
	var x Stats
	_ = s.db.QueryRow(`SELECT count(*), sum(CASE WHEN last_status='online' THEN 1 ELSE 0 END) FROM hosts`).Scan(&x.Hosts, &x.Online)
	midnight := now().Truncate(24 * time.Hour)
	day := time.Now().Format("2006-01-02") + "T00:00:00"
	_ = midnight
	_ = s.db.QueryRow(`SELECT count(*), sum(CASE WHEN status IN ('failed','timeout','error') THEN 1 ELSE 0 END)
		FROM runs WHERE started_at >= ?`, day).Scan(&x.RunsToday, &x.FailedToday)
	_ = s.db.QueryRow(`SELECT count(*) FROM approvals WHERE status='pending'`).Scan(&x.Pending)
	return x, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) Exec(query string, args ...any) (sql.Result, error) { return s.db.Exec(query, args...) }

func (s *Store) QueryRow(query string, args ...any) *sql.Row { return s.db.QueryRow(query, args...) }

func (s *Store) Query(query string, args ...any) (*sql.Rows, error) {
	return s.db.Query(query, args...)
}

func (s *Store) Ping() error { return s.db.Ping() }

var ErrNotFound = sql.ErrNoRows

func ValidateHost(h *Host) error {
	if strings.TrimSpace(h.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if strings.TrimSpace(h.Addr) == "" {
		return fmt.Errorf("address is required")
	}
	if strings.TrimSpace(h.Username) == "" {
		return fmt.Errorf("username is required")
	}
	if h.Port <= 0 || h.Port > 65535 {
		return fmt.Errorf("port must be 1..65535")
	}
	switch h.AuthType {
	case "password", "key", "agent":
	default:
		return fmt.Errorf("authType must be password, key or agent")
	}
	return nil
}
