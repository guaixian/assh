// Package redact keeps real secrets on this machine.
//
// Before any text goes to a model provider it is scanned for credentials,
// tokens, personal data and the user's own sensitive words. Each value is
// replaced with a deterministic placeholder such as {{API_KEY_3KQ7X2M9}};
// the mapping is encrypted and kept locally. A reply that mentions a
// placeholder has it restored before the user sees it, so only the provider
// never sees the real value.
//
// The same value always becomes the same placeholder (keyed by the local
// vault), which keeps conversations cache-friendly and readable turn after
// turn. Placeholders are also never two values.
package redact

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/vault"
)

type Rule struct {
	Kind  string `json:"kind"`
	Regex string `json:"regex"`
}

type Options struct {
	Enabled      bool     `json:"enabled"`
	Secrets      bool     `json:"secrets"`
	Personal     bool     `json:"personal"`
	Hostnames    bool     `json:"hostnames"`
	Words        []string `json:"words"`
	WordsAnyCase bool     `json:"wordsAnyCase"`
	WordsWhole   bool     `json:"wordsWhole"`
	Allow        []string `json:"allow"`
	Rules        []Rule   `json:"rules"`
}

func DefaultOptions() Options {
	return Options{
		Enabled:      true,
		Secrets:      true,
		Personal:     true,
		Hostnames:    false,
		WordsAnyCase: true,
		WordsWhole:   false,
	}
}

type Hit struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

type Result struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
	Hits  []Hit  `json:"hits"`
	// Placeholders are the values actually swapped, never the values.
	Placeholders []string `json:"placeholders"`
}

type span struct {
	start, end int
	kind, val  string
}

type compiledRule struct {
	kind string
	re   *regexp.Regexp
}

type Engine struct {
	mu    sync.RWMutex
	v     *vault.Vault
	db    *store.Store
	opts  Options
	rules []compiledRule
	// placeholder -> real value, and value -> placeholder
	known   map[string]string
	reverse map[string]string
	loaded  bool // persisted mappings have been merged in
}

var placeholderRE = regexp.MustCompile(`\{\{([A-Z][A-Z0-9_]{0,31}_[A-Z2-7]{4,})\}\}`)

func New(v *vault.Vault, db *store.Store) (*Engine, error) {
	e := &Engine{v: v, db: db, opts: DefaultOptions(), known: map[string]string{}, reverse: map[string]string{}}
	return e, e.compile()
}

func (e *Engine) Options() Options {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.opts
}

func (e *Engine) SetOptions(o Options) error {
	e.mu.Lock()
	e.opts = o
	e.mu.Unlock()
	return e.compile()
}

func (e *Engine) compile() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []compiledRule
	for _, r := range e.opts.Rules {
		r.Kind = normalizeKind(r.Kind)
		if strings.TrimSpace(r.Regex) == "" {
			continue
		}
		re, err := regexp.Compile(r.Regex)
		if err != nil {
			return fmt.Errorf("masking rule %s: %w", r.Kind, err)
		}
		out = append(out, compiledRule{kind: r.Kind, re: re})
	}
	e.rules = out
	return nil
}

// Remember registers a known secret (a host password, a private key, the AI
// API key). It is masked wherever it appears, even without a recognisable
// shape. Short values are ignored so a password like "root" cannot destroy
// readable text.
func (e *Engine) Remember(kind, value string) {
	value = strings.TrimSpace(value)
	if len(value) < 6 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ph := "{{" + e.v.Tag(kind, value) + "}}"
	if _, ok := e.reverse[value]; ok {
		return
	}
	e.reverse[value] = ph
	e.known[ph] = value
	enc, err := e.v.Encrypt(value)
	if err == nil {
		_ = e.db.SaveRedaction(strings.Trim(ph, "{}"), enc, kind)
	}
}

// Forget drops an in-memory secret mapping (used when a host is deleted or
// its password changes). The persisted mapping is cleared too when asked.
func (e *Engine) Forget(value string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ph, ok := e.reverse[value]; ok {
		delete(e.reverse, value)
		delete(e.known, ph)
		if e.db != nil {
			_ = e.db.DeleteRedaction(strings.Trim(ph, "{}"))
		}
	}
}

var knownPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"PRIVATE_KEY", regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"JWT", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)},
	{"AWS_KEY", regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\b`)},
	{"GITHUB_TOKEN", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)},
	{"GITHUB_TOKEN", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`)},
	{"GITLAB_TOKEN", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)},
	{"OPENAI_KEY", regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}\b`)},
	{"ANTHROPIC_KEY", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
	{"SLACK_TOKEN", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{"GOOGLE_KEY", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`)},
	{"HUGGINGFACE_TOKEN", regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}\b`)},
	{"NPM_TOKEN", regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}\b`)},
	{"DOCKER_TOKEN", regexp.MustCompile(`\bdckr_pat_[A-Za-z0-9_-]{20,}\b`)},
	{"STRIPE_KEY", regexp.MustCompile(`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`)},
	{"SHOPIFY_TOKEN", regexp.MustCompile(`\bshp(at|ca|pa|ss)_[A-Fa-f0-9]{32}\b`)},
	{"TELEGRAM_TOKEN", regexp.MustCompile(`\b[0-9]{8,10}:[A-Za-z0-9_-]{35}\b`)},
	{"BEARER", regexp.MustCompile(`(?i)\b(?:bearer|authorization)\s*[:=]?\s*([A-Za-z0-9._~+/-]{16,}=*)`)},
	{"BASIC_AUTH", regexp.MustCompile(`(?i)\bauthorization\s*[:=]\s*basic\s+([A-Za-z0-9+/=]{8,})`)},
	{"BASIC_AUTH", regexp.MustCompile(`(?i)\bbasic\s+([A-Za-z0-9+/]{12,}={0,2})\b`)},
	// Assignment rules. Keys may be quoted (JSON: "password": "…") and may
	// carry a prefix (DB_PASSWORD=…, AWS_SECRET_ACCESS_KEY=…).
	{"PASSWORD", regexp.MustCompile(`(?i)["']?[A-Za-z0-9_-]*?(?:password|passwd|pwd)["']?\s*[:=]\s*(?:"([^"\n]{4,})"|'([^'\n]{4,})'|([^\s,;'"\n]{4,}))`)},
	{"API_KEY", regexp.MustCompile(`(?i)["']?[A-Za-z0-9_-]*?(?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|secret|client[_-]?secret|auth[_-]?token|access[_-]?token|refresh[_-]?token|private[_-]?key)["']?\s*[:=]\s*(?:"([^"\n]{4,})"|'([^'\n]{4,})'|([^\s,;'"\n]{6,}))`)},
	{"CONNECTION_URL", regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]{1,15}://[^\s:/@]+:([^\s@/]{3,})@[^\s]+`)},
	{"PRIVATE_IP", nil}, // compiled below when Hostnames is on
}

var (
	emailRE = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	phoneRE = regexp.MustCompile(`(?:\+?86[-\s]?)?1[3-9]\d[-\s]?\d{4}[-\s]?\d{4}\b|\+\d{1,3}[\s.-]?\(?\d{2,4}\)?[\s.-]?\d{3,4}[\s.-]?\d{3,4}\b`)
	ipv4RE  = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`)
	uuidRE  = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}\b`)
	cardRE  = regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`)
	cnIDRE  = regexp.MustCompile(`\b[1-9]\d{5}(?:18|19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[0-9Xx]\b`)
)

func (e *Engine) Redact(text string) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked()
	return e.redactLocked(text, e.opts)
}

// RedactForced applies secret masking even if the user switched general
// masking off. It is used for AI calls, where leaking a credential is never
// acceptable.
func (e *Engine) RedactForced(text string) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked()
	o := e.opts
	o.Enabled = true
	o.Secrets = true
	return e.redactLocked(text, o)
}

func (e *Engine) RedactWith(o Options, text string) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked()
	return e.redactLocked(text, o)
}

// PreviewOnly masks for the settings page without storing new mappings.
func (e *Engine) PreviewOnly(text string) Result {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.opts.Enabled {
		return Result{Text: text}
	}
	return e.redactLockedRead(text, e.opts)
}

// refreshLocked loads persisted mappings lazily so restoration works after a
// restart even if no new request carried the value.
func (e *Engine) refreshLocked() {
	if e.loaded {
		return
	}
	e.loaded = true
	if e.db == nil {
		return
	}
	rows, err := e.db.Query(`SELECT placeholder, enc_value FROM redactions ORDER BY created_at LIMIT 5000`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var ph, enc string
		if rows.Scan(&ph, &enc) != nil {
			continue
		}
		if val, err := e.v.Decrypt(enc); err == nil && val != "" {
			e.known["{{"+ph+"}}"] = val
			e.reverse[val] = "{{" + ph + "}}"
		}
	}
}

func (e *Engine) redactLocked(text string, o Options) Result {
	if text == "" {
		return Result{Text: text}
	}
	if !o.Enabled {
		return Result{Text: text}
	}
	spans := e.findSpans(text, o)
	if len(spans) == 0 {
		return Result{Text: text}
	}
	spans = mergeSpans(spans, len(text))
	counts := map[string]int{}
	places := map[string]bool{}
	var b strings.Builder
	last := 0
	for _, s := range spans {
		b.WriteString(text[last:s.start])
		kind := s.kind
		if kind == "" {
			kind = "SECRET"
		}
		var ph string
		if old, ok := e.reverse[s.val]; ok {
			ph = old
		} else {
			ph = "{{" + e.v.Tag(kind, s.val) + "}}"
			e.known[ph] = s.val
			e.reverse[s.val] = ph
			enc, err := e.v.Encrypt(s.val)
			if err == nil {
				_ = e.db.SaveRedaction(strings.Trim(ph, "{}"), enc, normalizeKind(kind))
			}
		}
		b.WriteString(ph)
		last = s.end
		counts[normalizeKind(kind)]++
		places[ph] = true
	}
	b.WriteString(text[last:])
	hits := make([]Hit, 0, len(counts))
	for k, n := range counts {
		hits = append(hits, Hit{Kind: k, Count: n})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Count > hits[j].Count })
	phl := make([]string, 0, len(places))
	for p := range places {
		phl = append(phl, p)
	}
	sort.Strings(phl)
	return Result{Text: b.String(), Count: len(spans), Hits: hits, Placeholders: phl}
}

// redactLockedRead is used while holding only a read lock.
func (e *Engine) redactLockedRead(text string, o Options) Result {
	spans := e.findSpans(text, o)
	if len(spans) == 0 {
		return Result{Text: text}
	}
	spans = mergeSpans(spans, len(text))
	counts := map[string]int{}
	var b strings.Builder
	last := 0
	for _, s := range spans {
		b.WriteString(text[last:s.start])
		ph := "{{PREVIEW_" + normalizeKind(s.kind) + "}}"
		if old, ok := e.reverse[s.val]; ok {
			ph = old
		}
		b.WriteString(ph)
		last = s.end
		counts[normalizeKind(s.kind)]++
	}
	b.WriteString(text[last:])
	hits := make([]Hit, 0, len(counts))
	for k, n := range counts {
		hits = append(hits, Hit{Kind: k, Count: n})
	}
	return Result{Text: b.String(), Count: len(spans), Hits: hits}
}

func (o Options) AllowValue(v string) bool {
	for _, a := range o.Allow {
		if strings.EqualFold(strings.TrimSpace(a), v) {
			return true
		}
	}
	return false
}

func (e *Engine) findSpans(text string, o Options) []span {
	var out []span
	addRe := func(re *regexp.Regexp, kind string) {
		if re == nil {
			return
		}
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 2 || m[0] < 0 {
				continue
			}
			start, end := m[0], m[1]
			// Prefer the first non-empty capture group; that is the value,
			// not the label around it.
			for i := 2; i+1 < len(m); i += 2 {
				if m[i] >= 0 {
					start, end = m[i], m[i+1]
					break
				}
			}
			if end <= start {
				continue
			}
			val := text[start:end]
			if strings.Contains(val, "{{") {
				continue
			}
			if o.AllowValue(val) || o.AllowValue(strings.Trim(strings.TrimSpace(val), `"'`)) {
				continue
			}
			out = append(out, span{start, end, normalizeKind(kind), val})
		}
	}
	if o.Secrets {
		for _, p := range knownPatterns {
			addRe(p.re, p.kind)
		}
		// Registered credentials (host passwords, CLI tokens, the AI key).
		for val := range e.reverse {
			if o.AllowValue(val) {
				continue
			}
			idx := 0
			for {
				i := strings.Index(text[idx:], val)
				if i < 0 {
					break
				}
				start := idx + i
				out = append(out, span{start, start + len(val), "SECRET", val})
				idx = start + len(val)
			}
		}
	}
	if o.Personal {
		addRe(emailRE, "EMAIL")
		addRe(phoneRE, "PHONE")
		addRe(cnIDRE, "ID_NUMBER")
		addRe(uuidRE, "UUID")
		for _, m := range cardRE.FindAllStringIndex(text, -1) {
			digits := digitsOnly(text[m[0]:m[1]])
			if len(digits) >= 13 && len(digits) <= 19 && luhn(digits) {
				out = append(out, span{m[0], m[1], "CARD", text[m[0]:m[1]]})
			}
		}
	}
	if o.Hostnames {
		addRe(ipv4RE, "IP")
	}
	for _, w := range o.Words {
		w = strings.TrimSpace(w)
		if w == "" || len(w) < 2 {
			continue
		}
		pat := regexp.QuoteMeta(w)
		if o.WordsWhole {
			pat = `\b` + pat + `\b`
		}
		re := regexp.MustCompile(pat)
		if o.WordsAnyCase {
			re = regexp.MustCompile(`(?i)` + pat)
		}
		addRe(re, "WORD")
	}
	for _, r := range e.rules {
		addRe(r.re, r.kind)
	}
	return out
}

func mergeSpans(in []span, n int) []span {
	sort.Slice(in, func(i, j int) bool {
		if in[i].start != in[j].start {
			return in[i].start < in[j].start
		}
		return in[i].end > in[j].end
	})
	out := make([]span, 0, len(in))
	lastEnd := -1
	for _, s := range in {
		if s.start < 0 || s.end > n || s.end <= s.start {
			continue
		}
		if s.start < lastEnd {
			continue
		}
		out = append(out, s)
		lastEnd = s.end
	}
	return out
}

// Restore puts real values back into a provider's reply. It only replaces
// placeholders that are in the local encrypted map.
func (e *Engine) Restore(text string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLocked()
	var b strings.Builder
	last := 0
	for _, m := range placeholderRE.FindAllStringSubmatchIndex(text, -1) {
		b.WriteString(text[last:m[0]])
		ph := text[m[0]:m[1]]
		if val, ok := e.known[ph]; ok {
			b.WriteString(val)
		} else {
			key := strings.Trim(ph, "{}")
			if e.db != nil {
				if enc, ok, err := e.db.RedactionValue(key); err == nil && ok {
					if val, err := e.v.Decrypt(enc); err == nil {
						e.known[ph] = val
						e.reverse[val] = ph
						b.WriteString(val)
						last = m[1]
						continue
					}
				}
			}
			b.WriteString(ph)
		}
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

// HasPlaceholder reports whether any locally known placeholder is present.
func (e *Engine) HasPlaceholder(text string) bool {
	return placeholderRE.MatchString(text)
}

// Count returns the number of distinct locally-held values. It reads the
// encrypted mapping table so the number survives a restart.
func (e *Engine) Count() int {
	e.mu.RLock()
	db := e.db
	known := len(e.known)
	e.mu.RUnlock()
	if db != nil {
		return db.RedactionCount()
	}
	return known
}

func normalizeKind(k string) string {
	k = strings.ToUpper(strings.TrimSpace(k))
	var b strings.Builder
	for _, r := range k {
		switch {
		case r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.':
			b.WriteByte('_')
		}
	}
	k = strings.Trim(b.String(), "_")
	if k == "" || k[0] < 'A' || k[0] > 'Z' {
		k = "SECRET_" + k
	}
	if len(k) > 30 {
		k = k[:30]
	}
	return k
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func luhn(s string) bool {
	sum, alt := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		n := int(s[i] - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// RandomTag is used only by tests and demo data.
func RandomTag() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return strings.ToUpper(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// Reconfigure is called when masking settings change.
func (e *Engine) Reconfigure(o Options) error { return e.SetOptions(o) }
