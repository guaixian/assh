package ai

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guaixian/assh/internal/store"
	"github.com/guaixian/assh/internal/util"
)

// TraceStep is one line of "how the last request was routed". The routing
// page renders these as they are; the gateway records them with every call.
type TraceStep struct {
	Kind string `json:"kind"` // why | rest | chosen | aside
	Text string `json:"text"`
}

// AccountInput is the writable shape of an AI account.
type AccountInput struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Model       string `json:"model"`
	Protocol    string `json:"protocol"`
	BaseURL     string `json:"baseUrl"`
	APIKey      string `json:"apiKey"`
	ClearKey    bool   `json:"clearKey"`
	Group       string `json:"group"`
	QuotaWindow string `json:"quotaWindow"` // 5h | week | month
	QuotaLimit  int64  `json:"quotaLimit"`  // tokens per window; 0 = unknown
	Priority    int    `json:"priority"`
	Enabled     bool   `json:"enabled"`
}

type sessionPick struct {
	AccountID string
	At        time.Time
}

var (
	sessMu   sync.Mutex
	sessions = map[string]sessionPick{}
)

const sessionTTL = 45 * time.Minute

// AccountViews returns every account with its quota window applied. When no
// account exists but a single provider is configured, a synthetic "默认账号"
// stands in, so the routing page always has something real to show.
func (e *Engine) AccountViews() []store.AIAccountView {
	rows, _ := e.db.AIAccounts()
	now := time.Now()
	out := make([]store.AIAccountView, 0, len(rows)+1)
	for i := range rows {
		a := e.applyReset(&rows[i], now)
		out = append(out, viewOf(a, now))
	}
	if len(out) == 0 {
		s := e.Settings()
		if s.Model != "" {
			a := store.AIAccount{ID: "", Name: "默认账号", Model: s.Model, Protocol: s.Protocol,
				BaseURL: s.BaseURL, Group: "默认", QuotaWindow: "week", Enabled: true}
			if enc := e.db.Setting("ai.api_key_enc"); enc != "" {
				a.APIKeyEnc = enc
			}
			a.WindowStart, a.ResetAt = now, nextReset("week", now)
			out = append(out, viewOf(a, now))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Resting != out[j].Resting {
			return !out[i].Resting
		}
		hi, hj := out[i].Usage >= .9, out[j].Usage >= .9
		if hi != hj {
			return !hi
		}
		if !out[i].ResetAt.Equal(out[j].ResetAt) {
			return out[i].ResetAt.Before(out[j].ResetAt)
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func viewOf(a store.AIAccount, now time.Time) store.AIAccountView {
	v := store.AIAccountView{AIAccount: a, HasKey: a.APIKeyEnc != "", Usage: -1}
	if a.QuotaLimit > 0 {
		v.Usage = float64(a.UsedTokens) / float64(a.QuotaLimit)
		if v.Usage > 1 {
			v.Usage = 1
		}
	}
	if a.CooldownUntil.After(now) {
		v.Resting = true
		v.CooldownMS = a.CooldownUntil.Sub(now).Milliseconds()
	}
	if !a.ResetAt.IsZero() {
		v.ResetInMS = a.ResetAt.Sub(now).Milliseconds()
		if v.ResetInMS < 0 {
			v.ResetInMS = 0
		}
	}
	return v
}

// SaveAccount creates or updates one account. The key is encrypted with the
// local master key and remembered for masking.
func (e *Engine) SaveAccount(in AccountInput) (*store.AIAccountView, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Model = strings.TrimSpace(in.Model)
	if in.Name == "" {
		return nil, errors.New("账号名称不能为空")
	}
	if in.Model == "" {
		return nil, errors.New("模型不能为空")
	}
	if in.Protocol == "" {
		in.Protocol = "openai"
	}
	if in.QuotaWindow != "5h" && in.QuotaWindow != "month" {
		in.QuotaWindow = "week"
	}
	now := time.Now()
	var a store.AIAccount
	if in.ID != "" {
		got, err := e.db.AIAccount(in.ID)
		if err != nil {
			return nil, err
		}
		a = *got
	} else {
		a = store.AIAccount{ID: util.ID("acct"), CreatedAt: now, WindowStart: now, ResetAt: nextReset(in.QuotaWindow, now)}
	}
	a.Name, a.Model, a.Protocol = in.Name, in.Model, in.Protocol
	a.BaseURL = strings.TrimSpace(in.BaseURL)
	a.Group = strings.TrimSpace(in.Group)
	a.Priority = in.Priority
	a.Enabled = in.Enabled
	if in.QuotaWindow != a.QuotaWindow || a.ResetAt.IsZero() {
		a.QuotaWindow = in.QuotaWindow
		a.WindowStart = now
		a.ResetAt = nextReset(a.QuotaWindow, now)
	}
	a.QuotaLimit = in.QuotaLimit
	if in.ClearKey {
		a.APIKeyEnc = ""
	} else if strings.TrimSpace(in.APIKey) != "" {
		enc, err := e.v.Encrypt(strings.TrimSpace(in.APIKey))
		if err != nil {
			return nil, err
		}
		a.APIKeyEnc = enc
		e.redact.Remember("AI_KEY", strings.TrimSpace(in.APIKey))
	}
	if err := e.db.SaveAIAccount(&a); err != nil {
		return nil, err
	}
	v := viewOf(a, now)
	return &v, nil
}

func (e *Engine) DeleteAccount(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("默认账号不能删除")
	}
	return e.db.DeleteAIAccount(id)
}

// ResetAccount clears a window and any rest, as if the allowance had just
// renewed. Useful after topping up or after a provider outage.
func (e *Engine) ResetAccount(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("默认账号不能重置")
	}
	a, err := e.db.AIAccount(id)
	if err != nil {
		return err
	}
	now := time.Now()
	a.UsedTokens = 0
	a.WindowStart, a.ResetAt = now, nextReset(a.QuotaWindow, now)
	a.CooldownUntil = time.Time{}
	a.LastError, a.LastStatus = "", ""
	return e.db.SaveAIAccount(a)
}

// SelectAccount picks the account for one request by the quota-first policy:
// the account whose allowance renews soonest goes first; a resting account
// goes last; one at 90% or more waits until the others cannot answer. A
// session that already answered keeps its account so the vendor's prompt
// cache survives.
func (e *Engine) SelectAccount(model, session string, toolResult bool) (Provider, store.AIAccount, []TraceStep, error) {
	rows, err := e.db.AIAccounts()
	if err != nil {
		return Provider{}, store.AIAccount{}, nil, err
	}
	now := time.Now()
	type cand struct {
		a       store.AIAccount
		usage   float64
		resting bool
	}
	var cands []cand
	for i := range rows {
		a := e.applyReset(&rows[i], now)
		if !a.Enabled {
			continue
		}
		if model != "" && a.Model != model && a.Group != model {
			continue
		}
		c := cand{a: a, usage: -1, resting: a.CooldownUntil.After(now)}
		if a.QuotaLimit > 0 {
			c.usage = float64(a.UsedTokens) / float64(a.QuotaLimit)
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		// No account matched. Fall back to the single provider, so an assh
		// install that never added accounts still routes exactly as before.
		p, err := e.provider()
		if err != nil {
			return Provider{}, store.AIAccount{}, nil, err
		}
		if p.Model == "" {
			return Provider{}, store.AIAccount{}, nil, errors.New("没有可用的 AI 账号，请先在设置里添加")
		}
		a := store.AIAccount{Name: "默认账号", Model: p.Model, Protocol: p.Protocol, BaseURL: p.BaseURL, Group: "默认", QuotaWindow: "week", Enabled: true}
		steps := []TraceStep{{Kind: "why", Text: fmt.Sprintf("没有已配置的账号，使用设置里的默认模型 %s。", p.Model)}}
		return p, a, steps, nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].resting != cands[j].resting {
			return !cands[i].resting
		}
		hi, hj := cands[i].usage >= .9, cands[j].usage >= .9
		if hi != hj {
			return !hi
		}
		if !cands[i].a.ResetAt.Equal(cands[j].a.ResetAt) {
			return cands[i].a.ResetAt.Before(cands[j].a.ResetAt)
		}
		if cands[i].a.Priority != cands[j].a.Priority {
			return cands[i].a.Priority < cands[j].a.Priority
		}
		return cands[i].a.Name < cands[j].a.Name
	})
	// What the policy did, for the trace under the stage.
	var steps []TraceStep
	models := map[string]bool{}
	for _, c := range cands {
		if c.a.Model != "" {
			models[c.a.Model] = true
		}
	}
	var names []string
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	group := model
	if group == "" {
		group = "全部模型"
	}
	steps = append(steps, TraceStep{Kind: "why", Text: fmt.Sprintf("请求了路由组 %s：%s", group, strings.Join(names, ", "))})
	for _, c := range cands {
		if c.resting {
			steps = append(steps, TraceStep{Kind: "rest", Text: fmt.Sprintf("%s 正在休息（%s，%s 恢复 · 还有 %s），排在最后。",
				c.a.Name, restReason(c.a.LastError), clockCN(c.a.CooldownUntil), leftCN(c.a.CooldownUntil.Sub(now)))})
		}
	}
	chosen := cands[0]
	// Keep the session's account when it can still answer: a tool result in
	// the same round would lose the vendor's cached prefix on a switch.
	if session != "" {
		sessMu.Lock()
		pick, ok := sessions[session]
		sessMu.Unlock()
		if ok && now.Sub(pick.At) < sessionTTL {
			for _, c := range cands {
				if c.a.ID == pick.AccountID && !c.resting && c.usage < .9 {
					chosen = c
					if toolResult {
						steps = append(steps, TraceStep{Kind: "why", Text: fmt.Sprintf("留在 %s：同一会话正在回传工具结果，此时换账号会丢掉厂商为它缓存的内容。", c.a.Name)})
					} else {
						steps = append(steps, TraceStep{Kind: "why", Text: fmt.Sprintf("留在 %s：同一会话保持缓存。", c.a.Name)})
					}
					break
				}
			}
		}
	}
	if chosen.usage >= .9 && !chosen.resting {
		steps = append(steps, TraceStep{Kind: "why", Text: fmt.Sprintf("%s 已用到 %.0f%%，等其他账号都无法响应时才用。", chosen.a.Name, chosen.usage*100)})
	}
	if !chosen.resting {
		steps = append(steps, TraceStep{Kind: "chosen", Text: fmt.Sprintf("%s 的额度最先重置（%s），排第一。", chosen.a.Name, clockCN(chosen.a.ResetAt))})
	}
	p, err := e.providerOf(chosen.a)
	if err != nil {
		return Provider{}, store.AIAccount{}, nil, err
	}
	return p, chosen.a, steps, nil
}

func (e *Engine) providerOf(a store.AIAccount) (Provider, error) {
	var key string
	if a.APIKeyEnc != "" {
		var err error
		key, err = e.v.Decrypt(a.APIKeyEnc)
		if err != nil {
			return Provider{}, err
		}
	}
	s := e.Settings()
	return Provider{Protocol: a.Protocol, BaseURL: a.BaseURL, APIKey: key, Model: a.Model,
		Temperature: s.Temperature, MaxTokens: s.MaxTokens}, nil
}

func (e *Engine) applyReset(a *store.AIAccount, now time.Time) store.AIAccount {
	if a.QuotaWindow == "" {
		a.QuotaWindow = "week"
	}
	if a.ResetAt.IsZero() {
		a.WindowStart, a.ResetAt = now, nextReset(a.QuotaWindow, now)
	} else if !now.Before(a.ResetAt) {
		a.UsedTokens = 0
		a.WindowStart = now
		a.ResetAt = nextReset(a.QuotaWindow, now)
	}
	return *a
}

// RecordAccountSuccess adds the request's tokens to the account's window and
// clears any rest.
func (e *Engine) RecordAccountSuccess(id string, tokens int64) {
	if id == "" {
		return
	}
	a, err := e.db.AIAccount(id)
	if err != nil {
		return
	}
	now := time.Now()
	*a = e.applyReset(a, now)
	a.UsedTokens += tokens
	_ = e.db.UpdateAIAccountUsage(id, a.UsedTokens, tsTime(a.WindowStart), tsTime(a.ResetAt), "", "ok", "")
}

// RecordAccountFailure puts an account to rest after a 429 or a provider
// error, so the next request skips it until the cooldown passes.
func (e *Engine) RecordAccountFailure(id, msg string, cooldown time.Duration) {
	if id == "" {
		return
	}
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	a, err := e.db.AIAccount(id)
	if err != nil {
		return
	}
	now := time.Now()
	*a = e.applyReset(a, now)
	until := now.Add(cooldown)
	_ = e.db.UpdateAIAccountUsage(id, a.UsedTokens, tsTime(a.WindowStart), tsTime(a.ResetAt), tsTime(until), "rest", msg)
}

// RememberSession ties a gateway session to the account that answered it.
func (e *Engine) RememberSession(session, accountID string) {
	if session == "" || accountID == "" {
		return
	}
	sessMu.Lock()
	sessions[session] = sessionPick{AccountID: accountID, At: time.Now()}
	for k, v := range sessions {
		if time.Since(v.At) > sessionTTL {
			delete(sessions, k)
		}
	}
	sessMu.Unlock()
}

func nextReset(window string, from time.Time) time.Time {
	loc := from.Location()
	switch window {
	case "5h":
		return from.Add(5 * time.Hour)
	case "month":
		y, m, _ := from.Date()
		return time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
	default: // week: the next Monday at midnight
		d := (8 - int(from.Weekday())) % 7
		if d == 0 {
			d = 7
		}
		y, m, day := from.AddDate(0, 0, d).Date()
		return time.Date(y, m, day, 0, 0, 0, 0, loc)
	}
}

func clockCN(t time.Time) string {
	if t.IsZero() {
		return "稍后"
	}
	now := time.Now()
	d := int(t.Sub(now).Hours() / 24)
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return "今天 " + t.Format("15:04")
	}
	if t.YearDay() == now.AddDate(0, 0, 1).YearDay() && t.Year() == now.Year() {
		return "明天 " + t.Format("15:04")
	}
	if d >= 0 && d < 7 {
		return "周" + []string{"日", "一", "二", "三", "四", "五", "六"}[t.Weekday()] + " " + t.Format("15:04")
	}
	return t.Format("01-02 15:04")
}

func leftCN(d time.Duration) string {
	if d <= 0 {
		return "即将恢复"
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%d 小时 %d 分钟", h, m)
	}
	return fmt.Sprintf("%d 分钟", m)
}

func restReason(msg string) string {
	if msg == "" {
		return "失败后休息"
	}
	if strings.Contains(msg, "429") || strings.Contains(strings.ToLower(msg), "rate") {
		return "429 · 限流"
	}
	if len([]rune(msg)) > 42 {
		msg = string([]rune(msg)[:42]) + "…"
	}
	return msg
}

func tsTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
