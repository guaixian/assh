package util

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// ID returns a short, sortable, URL-safe identifier.
func ID(prefix string) string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	ts := fmt.Sprintf("%08x", uint32(time.Now().Unix()))
	return prefix + "_" + ts + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

func Hex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// FmtTime is the one time format the UI receives.
func FmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SSHBlock is one Host block from ~/.ssh/config.
type SSHBlock struct {
	Alias  string
	Values map[string]string
}

// ParseSSHConfig is a tolerant parser: it understands Host blocks, ignores
// wildcards and comments, and keeps the last value of repeated keys.
func ParseSSHConfig(data string) []SSHBlock {
	var blocks []SSHBlock
	var cur *SSHBlock
	for _, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.ToLower(fields[0])
		val := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		if key == "host" {
			for _, n := range strings.Fields(val) {
				if strings.ContainsAny(n, "*?") {
					continue
				}
				blocks = append(blocks, SSHBlock{Alias: n, Values: map[string]string{}})
			}
			if len(blocks) > 0 {
				cur = &blocks[len(blocks)-1]
			}
			continue
		}
		if cur != nil {
			cur.Values[key] = val
		}
	}
	return blocks
}

// Tail keeps the last n bytes without cutting a UTF-8 rune.
func Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && (s[0]&0xC0) == 0x80 {
		s = s[1:]
	}
	return "…" + s
}

// Truncate cuts at n bytes without cutting a rune, adding a marker.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && (s[len(s)-1]&0xC0) == 0x80 {
		s = s[:len(s)-1]
	}
	return s + "\n… (truncated)"
}
