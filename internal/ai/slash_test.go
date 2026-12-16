package ai

import (
	"testing"

	"github.com/oulanxian/assh/internal/store"
)

func TestParseMentions(t *testing.T) {
	hosts := []store.Host{
		{ID: "h1", Name: "web1", Addr: "10.0.0.1", Group: "生产", Tags: []string{"nginx"}},
		{ID: "h2", Name: "web2", Addr: "10.0.0.2", Group: "生产", Tags: []string{"nginx"}},
		{ID: "h3", Name: "db-main", Addr: "10.0.0.3", Group: "数据", Tags: []string{"pg"}},
	}
	cases := []struct {
		msg  string
		want []string
	}{
		{"/health @web1", []string{"h1"}},
		{"@db 检查磁盘", []string{"h3"}},                // unique prefix
		{"@group:生产 检查磁盘", []string{"h1", "h2"}},    // group
		{"@tag:pg 备份", []string{"h3"}},              // tag
		{"@all uptime", []string{"h1", "h2", "h3"}}, // all
		{"@web1 @db-main 对比负载", []string{"h1", "h3"}},
		{"检查磁盘", nil},
	}
	for _, c := range cases {
		_, ids, _ := ParseMentions(c.msg, hosts)
		if len(ids) != len(c.want) {
			t.Errorf("%q: got %v want %v", c.msg, ids, c.want)
			continue
		}
		for i := range ids {
			if ids[i] != c.want[i] {
				t.Errorf("%q: got %v want %v", c.msg, ids, c.want)
			}
		}
	}
	clean, _, unknown := ParseMentions("/health @web1", hosts)
	if clean != "/health" {
		t.Errorf("clean = %q", clean)
	}
	if len(unknown) != 0 {
		t.Errorf("unknown = %v", unknown)
	}
	_, _, unknown = ParseMentions("@nope 检查", hosts)
	if len(unknown) != 1 {
		t.Errorf("unknown mention not reported: %v", unknown)
	}
}
