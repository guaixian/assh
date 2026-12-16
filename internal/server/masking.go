package server

import (
	"time"

	"github.com/oulanxian/assh/internal/redact"
	"github.com/oulanxian/assh/internal/store"
	"github.com/oulanxian/assh/internal/util"
)

// maskEvent is one request masking changed. It keeps only the text the
// provider actually saw (placeholders, never the real value) and the rule
// names that matched, so the masking page can show what happened without
// keeping secrets in memory or on disk.
type maskEvent = store.MaskEvent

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
	hs := make([]store.MaskHit, 0, len(hits))
	for _, h := range hits {
		hs = append(hs, store.MaskHit{Kind: h.Kind, Count: h.Count})
	}
	ev := store.MaskEvent{
		ID: util.ID("mask"), At: time.Now().UTC(), Route: route, Model: model,
		Count: count, Kinds: kindsOf(hits), Hits: hs, Sample: clipRunes(sample, 1600),
	}
	if s.DB != nil {
		if err := s.DB.SaveMaskEvent(ev); err != nil && s.Logf != nil {
			s.Logf("save mask event: %v", err)
		}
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
	// The database is the source of truth so records survive a restart; the
	// in-memory copy is only a fallback when a write failed.
	if s.DB != nil {
		if evs, err := s.DB.MaskEvents(120); err == nil && len(evs) > 0 {
			return evs
		}
	}
	s.maskMu.Lock()
	defer s.maskMu.Unlock()
	out := make([]maskEvent, len(s.maskLog))
	copy(out, s.maskLog)
	return out
}
