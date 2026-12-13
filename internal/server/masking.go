package server

import (
	"time"

	"github.com/guaixian/assh/internal/redact"
	"github.com/guaixian/assh/internal/util"
)

// maskEvent is one request masking changed. It keeps only the text the
// provider actually saw (placeholders, never the real value) and the rule
// names that matched, so the masking page can show what happened without
// keeping secrets in memory or on disk.
type maskEvent struct {
	ID     string       `json:"id"`
	At     time.Time    `json:"at"`
	Route  string       `json:"route"`
	Model  string       `json:"model"`
	Count  int          `json:"count"`
	Kinds  []string     `json:"kinds"`
	Hits   []redact.Hit `json:"hits,omitempty"`
	Sample string       `json:"sample,omitempty"`
}

func kindsOf(hits []redact.Hit) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, h := range hits {
		if h.Kind == "" || seen[h.Kind] {
			continue
		}
		seen[h.Kind] = true
		out = append(out, h.Kind)
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (s *Server) recordMask(route, model, sample string, count int, hits []redact.Hit) {
	if count <= 0 {
		return
	}
	ev := maskEvent{
		ID: util.ID("mask"), At: time.Now().UTC(), Route: route, Model: model,
		Count: count, Kinds: kindsOf(hits), Hits: hits, Sample: clipRunes(sample, 1600),
	}
	s.maskMu.Lock()
	s.maskLog = append([]maskEvent{ev}, s.maskLog...)
	if len(s.maskLog) > 120 {
		s.maskLog = s.maskLog[:120]
	}
	s.maskMu.Unlock()
	s.Hub.Publish("mask_recorded", ev)
}

func (s *Server) maskEvents() []maskEvent {
	s.maskMu.Lock()
	defer s.maskMu.Unlock()
	return append([]maskEvent(nil), s.maskLog...)
}
