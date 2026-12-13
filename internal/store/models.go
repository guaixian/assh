package store

import "time"

// Host is a server assh can reach. Secret material lives in *Enc fields and
// is never serialized to the browser.
type Host struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Addr        string    `json:"addr"`
	Port        int       `json:"port"`
	Username    string    `json:"username"`
	AuthType    string    `json:"authType"` // password | key | agent
	PasswordEnc string    `json:"-"`
	KeyPath     string    `json:"keyPath,omitempty"`
	KeyPassEnc  string    `json:"-"`
	AgentSock   string    `json:"agentSock,omitempty"`
	Jump        string    `json:"jump,omitempty"`
	Group       string    `json:"group,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	Note        string    `json:"note,omitempty"`
	ReadOnly    bool      `json:"readOnly"`
	HostKey     string    `json:"hostKey,omitempty"` // SHA256:… pinned on first trust
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	LastSeen    time.Time `json:"lastSeen"`
	LastLatency int64     `json:"lastLatencyMs"`
	LastStatus  string    `json:"lastStatus"`
}

// HostView is what the web API returns: no password, no key passphrase, no
// private key path unless the user asked for it locally.
type HostView struct {
	Host
	HasPassword      bool `json:"hasPassword"`
	HasKeyPass       bool `json:"hasKeyPass"`
	HasPasswordLogin bool `json:"hasPasswordLogin"`
	Online           bool `json:"online"`
}

// Run is one command execution, human-, AI- or CLI-initiated.
type Run struct {
	ID         string    `json:"id"`
	HostID     string    `json:"hostId"`
	HostName   string    `json:"hostName"`
	Command    string    `json:"command"`
	Cwd        string    `json:"cwd,omitempty"`
	Via        string    `json:"via"`    // web | ai | cli | mcp | plugin | schedule
	Risk       string    `json:"risk"`   // safe | caution | destructive
	Actor      string    `json:"actor"`  // human | ai | system | plugin name
	Status     string    `json:"status"` // running | success | failed | timeout | denied | error
	ExitCode   int       `json:"exitCode"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
	Truncated  bool      `json:"truncated"`
	DurationMS int64     `json:"durationMs"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt"`
	ApprovalID string    `json:"approvalId,omitempty"`
	Redacted   int       `json:"redacted"` // count masked before any AI saw it
}

type ChatSession struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type ChatMessage struct {
	ID        int64     `json:"id"`
	SessionID string    `json:"sessionId"`
	Role      string    `json:"role"` // user | assistant | tool | system
	Content   string    `json:"content"`
	ToolJSON  string    `json:"toolJson,omitempty"`
	MetaJSON  string    `json:"metaJson,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type Approval struct {
	ID        string    `json:"id"`
	HostID    string    `json:"hostId"`
	HostName  string    `json:"hostName"`
	Command   string    `json:"command"`
	Risk      string    `json:"risk"`
	Reason    string    `json:"reason"`
	Actor     string    `json:"actor"`
	Status    string    `json:"status"` // pending | approved | denied | expired
	RunID     string    `json:"runId,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	DecidedAt time.Time `json:"decidedAt,omitempty"`
}

type AuditEntry struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	HostID string    `json:"hostId,omitempty"`
	Detail string    `json:"detail"`
	Risk   string    `json:"risk,omitempty"`
	IP     string    `json:"ip,omitempty"`
}

type ChatReply struct {
	Content  string    `json:"content"`
	Redacted int       `json:"redacted"`
	Hits     []MaskHit `json:"hits"`
}

type MaskHit struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

type Snapshot struct {
	Hosts      []HostView `json:"hosts"`
	Stats      Stats      `json:"stats"`
	RecentRuns []Run      `json:"recentRuns"`
	Approvals  []Approval `json:"approvals"`
	Server     ServerInfo `json:"server"`
}

type Stats struct {
	Hosts       int   `json:"hosts"`
	Online      int   `json:"online"`
	RunsToday   int   `json:"runsToday"`
	FailedToday int   `json:"failedToday"`
	AITokens    int64 `json:"aiTokens"`
	Pending     int   `json:"pending"`
}

type ServerInfo struct {
	Version  string    `json:"version"`
	BaseURL  string    `json:"baseUrl"`
	Started  time.Time `json:"started"`
	ReadOnly bool      `json:"readOnly"`
	Masking  bool      `json:"masking"`
}

// AIAccount is one model account behind the local gateway: a provider key or
// subscription with its own quota window. Secret material lives in APIKeyEnc
// and never reaches the browser.
type AIAccount struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Model         string    `json:"model"`
	Protocol      string    `json:"protocol"` // openai | anthropic
	BaseURL       string    `json:"baseUrl"`
	APIKeyEnc     string    `json:"-"`
	Group         string    `json:"group,omitempty"`
	QuotaWindow   string    `json:"quotaWindow"` // 5h | week | month
	QuotaLimit    int64     `json:"quotaLimit"`  // tokens per window; 0 = unknown
	UsedTokens    int64     `json:"usedTokens"`
	WindowStart   time.Time `json:"windowStart"`
	ResetAt       time.Time `json:"resetAt"`
	CooldownUntil time.Time `json:"cooldownUntil"`
	LastError     string    `json:"lastError,omitempty"`
	LastStatus    string    `json:"lastStatus,omitempty"`
	Priority      int       `json:"priority"`
	Enabled       bool      `json:"enabled"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// AIAccountView is what the web API returns: no key, plus the quota figures
// the routing page needs.
type AIAccountView struct {
	AIAccount
	HasKey     bool    `json:"hasKey"`
	Usage      float64 `json:"usage"` // 0..1, -1 when the limit is unknown
	Resting    bool    `json:"resting"`
	ResetInMS  int64   `json:"resetInMs"`
	CooldownMS int64   `json:"cooldownMs"`
}
