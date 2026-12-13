package policy

import "testing"

func TestClassifyReadOnly(t *testing.T) {
	for _, c := range []string{
		"ls -la /var/log",
		"df -h",
		"ps aux | grep nginx",
		"systemctl status nginx",
		"journalctl -u nginx -n 50 --no-pager",
		"cat /etc/os-release",
		"docker ps -a",
		"kubectl get pods -A",
		"git -C /srv/app status",
		"free -m && uptime",
	} {
		if got := Classify(c); got.Level != Safe {
			t.Errorf("%q => %v (%s), want safe", c, got.Level, got.Reason)
		}
	}
}

func TestClassifyDestructive(t *testing.T) {
	for _, c := range []string{
		"rm -rf /",
		"rm -rf /*",
		"sudo rm -rf /var/lib",
		"mkfs.ext4 /dev/sda1",
		"dd if=/dev/zero of=/dev/sda",
		"shutdown -h now",
		"reboot",
		"systemctl stop nginx",
		"killall -9 nginx",
		"chmod -R 777 /",
		"DROP DATABASE prod",
		"DELETE FROM users",
		"docker rm -f web",
		"kubectl delete pod web",
		"crontab -r",
		"userdel alice",
		"iptables -F",
		"> /etc/hosts",
	} {
		if got := Classify(c); got.Level != Destructive {
			t.Errorf("%q => %v (%s), want destructive", c, got.Level, got.Reason)
		}
	}
}

func TestClassifyCaution(t *testing.T) {
	for _, c := range []string{
		"apt-get install nginx",
		"echo hi > /tmp/a",
		"curl -X POST https://example.com/hook",
		"bash deploy.sh",
		"sudo cat /etc/shadow",
		"ls $(whoami)",
		"find / -name '*.log' -delete",
	} {
		if got := Classify(c); got.Level == Safe {
			t.Errorf("%q => safe, want caution/destructive", c)
		}
	}
}

func TestReadOnlyHost(t *testing.T) {
	if AllowedOnReadOnly(Classify("systemctl restart nginx").Level) {
		t.Fatal("read-only host must not allow restart")
	}
	if !AllowedOnReadOnly(Classify("uptime").Level) {
		t.Fatal("read-only host should allow uptime")
	}
}
