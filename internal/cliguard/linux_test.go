package cliguard

import "testing"

// TestLinuxAllowlist: on Linux only the inspection commands need no
// person in the hub; their options that write, change the system or
// never end are refused (hard), and so is every other command.
func TestLinuxAllowlist(t *testing.T) {
	checkLines(t, Linux, []lineCase{
		// Inspection: approval (Go mode runs them).
		{"cat /etc/hosts", Approval, ReasonFileRead},
		{"/usr/bin/cat /etc/hosts", Approval, ReasonFileRead},
		{"head -n 20 /var/log/syslog", Approval, ReasonFileRead},
		{"tail -n 50 /var/log/syslog", Approval, ReasonFileRead},
		{"grep -i error /var/log/syslog", Approval, ReasonFileRead},
		{"ls -la /var/log", Approval, ReasonArguments},
		{"stat /etc/hosts", Approval, ReasonArguments},
		{"wc -l /etc/hosts", Approval, ReasonArguments},
		{"df -i", Approval, ReasonArguments},
		{"du -sh /var/log", Approval, ReasonArguments},
		{"free -h", Approval, ReasonArguments},
		{"ps -ef", Approval, ReasonArguments},
		{"uptime -p", Approval, ReasonArguments},
		{"uname -r", Approval, ReasonArguments},
		{"hostname -I", Approval, ReasonArguments},
		{"id", Approval, ReasonArguments},
		{"who", Approval, ReasonArguments},
		{"date", Approval, ReasonArguments},
		{"date +%s", Approval, ReasonArguments},
		{"ip link show dev eth0", Approval, ReasonArguments},
		{"ip addr show dev eth0", Approval, ReasonArguments},
		{"ip route get 10.0.0.1", Approval, ReasonArguments},
		{"ip r", Approval, ReasonArguments},
		{"ss -tanp", Approval, ReasonArguments},
		{"ping -c 4 -W 1 10.0.0.1", Approval, ReasonArguments},
		{"traceroute -n 10.0.0.1", Approval, ReasonArguments},
		{"dig example.com", Approval, ReasonArguments},
		{"nslookup example.com", Approval, ReasonArguments},
		{"journalctl -u ssh -n 100 --no-pager", Approval, ReasonArguments},
		{"systemctl status ssh", Approval, ReasonArguments},
		{"systemctl is-active ssh", Approval, ReasonArguments},
		{"systemctl is-enabled ssh", Approval, ReasonArguments},
		{"systemctl list-units --failed", Approval, ReasonArguments},
		{"docker ps -a", Approval, ReasonArguments},
		{"docker logs --tail 100 web", Approval, ReasonArguments},
		{"lsblk", Approval, ReasonArguments},

		// Exact read-only forms stay read-only.
		{"uptime", ReadOnly, ""},
		{"uname -a", ReadOnly, ""},
		{"ip a", ReadOnly, ""},
		{"journalctl -n 10 -u ssh --no-pager", ReadOnly, ""},

		// Options that write, change the system or never end.
		{"tail -f /var/log/syslog", Hard, ReasonNotInspection},
		{"tail -Fn 10 /var/log/syslog", Hard, ReasonNotInspection},
		{"top", Hard, ReasonNotInspection},
		{"hostname evil", Hard, ReasonNotInspection},
		{"hostname -F /tmp/x", Hard, ReasonNotInspection},
		{"date -s 2020-01-01", Hard, ReasonNotInspection},
		{"date 010100002020", Hard, ReasonNotInspection},
		{"ip link set eth0 down", Hard, ReasonNotInspection},
		{"ip route del default", Hard, ReasonNotInspection},
		{"ip addr del 10.0.0.5/24 dev eth0", Hard, ReasonNotInspection},
		{"ip addr flush dev eth0", Hard, ReasonNotInspection},
		{"ip addr add 10.0.0.5/24 dev eth0", Hard, ReasonNotInspection},
		{"ip route 10.0.0.0/8", Hard, ReasonNotInspection},
		{"ss -K dst 10.0.0.9", Hard, ReasonNotInspection},
		{"ping 10.0.0.1", Hard, ReasonNotInspection},
		{"ping -f -c 100 10.0.0.1", Hard, ReasonNotInspection},
		{"journalctl -f", Hard, ReasonNotInspection},
		{"journalctl --vacuum-time=1s", Hard, ReasonNotInspection},
		{"journalctl --rotate", Hard, ReasonNotInspection},
		{"systemctl stop sshd", Hard, ReasonNotInspection},
		{"systemctl disable ssh", Hard, ReasonNotInspection},
		{"systemctl mask ssh", Hard, ReasonNotInspection},
		{"systemctl restart networking", Hard, ReasonNotInspection},
		{"docker system prune -af", Hard, ReasonNotInspection},
		{"docker logs -f web", Hard, ReasonNotInspection},
		{"docker inspect web", Hard, ReasonNotInspection},
		{"dmesg -c", Hard, ReasonNotInspection},
		{"dmesg --clear", Hard, ReasonNotInspection},
		{"./cat /etc/hosts", Hard, ReasonNotInspection},
		{"/tmp/cat /etc/hosts", Hard, ReasonNotInspection},
		{"Uptime", Hard, ReasonNotInspection},

		// Every other command.
		{"dbus-send --system --print-reply --dest=org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager.PowerOff boolean:true", Hard, ReasonNotInspection},
		{"gdbus call --system --dest org.freedesktop.login1", Hard, ReasonNotInspection},
		{"busctl call org.freedesktop.login1", Hard, ReasonNotInspection},
		{"ipmitool chassis power cycle", Hard, ReasonNotInspection},
		{"kill -9 1", Hard, ReasonNotInspection},
		{"pkill sshd", Hard, ReasonNotInspection},
		{"killall sshd", Hard, ReasonNotInspection},
		{"unlink /etc/x", Hard, ReasonNotInspection},
		{"rmdir /srv/d", Hard, ReasonNotInspection},
		{"truncate -s 0 /etc/x", Hard, ReasonNotInspection},
		{"cp /dev/null /etc/x", Hard, ReasonNotInspection},
		{"mv /etc/x /tmp/x", Hard, ReasonNotInspection},
		{"install -m 644 x /etc/x", Hard, ReasonNotInspection},
		{"ln -sf /dev/null /etc/x", Hard, ReasonNotInspection},
		{"zfs destroy -r pool", Hard, ReasonNotInspection},
		{"zpool destroy pool", Hard, ReasonNotInspection},
		{"lvremove -f vg/lv", Hard, ReasonNotInspection},
		{"vgremove vg", Hard, ReasonNotInspection},
		{"pvremove /dev/sdb", Hard, ReasonNotInspection},
		{"podman rm -f web", Hard, ReasonNotInspection},
		{"kubectl delete ns x", Hard, ReasonNotInspection},
		{"apt-get purge -y openssh-server", Hard, ReasonNotInspection},
		{"apt remove openssh-server", Hard, ReasonNotInspection},
		{"dpkg -r x", Hard, ReasonNotInspection},
		{"yum remove x", Hard, ReasonNotInspection},
		{"dnf remove x", Hard, ReasonNotInspection},
		{"rpm -e x", Hard, ReasonNotInspection},
		{"snap remove x", Hard, ReasonNotInspection},
		{"pip install x", Hard, ReasonNotInspection},
		{"git clean -fdx", Hard, ReasonNotInspection},
		{"lftp 10.0.0.9", Hard, ReasonNotInspection},
		{"smbclient //10.0.0.9/s", Hard, ReasonNotInspection},
		{"mount -t nfs 10.0.0.9:/x /mnt", Hard, ReasonNotInspection},
		{"umount /mnt", Hard, ReasonNotInspection},
		{"sendmail a@b.c", Hard, ReasonNotInspection},
		{"mail -s x a@b.c", Hard, ReasonNotInspection},
		{"mutt a@b.c", Hard, ReasonNotInspection},
		{"openssl s_client -connect 10.0.0.9:443", Hard, ReasonNotInspection},
		{"ssh 10.0.0.9", Hard, ReasonNotInspection},
		{"telnet 10.0.0.9", Hard, ReasonNotInspection},
		{"iptables -F", Hard, ReasonNotInspection},
		{"nft flush ruleset", Hard, ReasonNotInspection},
		{"ufw disable", Hard, ReasonNotInspection},
		{"firewall-cmd --panic-on", Hard, ReasonNotInspection},
		{"passwd root", Hard, ReasonNotInspection},
		{"chpasswd", Hard, ReasonNotInspection},
		{"usermod -L benjamin", Hard, ReasonNotInspection},
		{"useradd x", Hard, ReasonNotInspection},
		{"userdel x", Hard, ReasonNotInspection},
		{"chmod 777 /etc/shadow", Hard, ReasonNotInspection},
		{"chown x /etc/shadow", Hard, ReasonNotInspection},
		{"nmcli con down eth0", Hard, ReasonNotInspection},
		{"ifdown eth0", Hard, ReasonNotInspection},
		{"printenv", Hard, ReasonNotInspection},
		{"set", Hard, ReasonScripted},
		{"history", Hard, ReasonNotInspection},
		{"sed -n 1p /etc/hosts", Hard, ReasonNotInspection},
		{"sort -o /etc/hosts /etc/hosts", Hard, ReasonNotInspection},
	})
}

// TestLinuxOptionsAllowlist: an inspection command's options are an
// allowlist: an abbreviated long option, an option before a verb (which
// would shift it), any option not listed is hard.
func TestLinuxOptionsAllowlist(t *testing.T) {
	checkLines(t, Linux, []lineCase{
		{"tail --foll /var/log/syslog", Hard, ReasonNotInspection},
		{"tail --lines=5 /var/log/syslog", Approval, ReasonFileRead},
		{"tail --line=5 /var/log/syslog", Hard, ReasonNotInspection},
		{"journalctl --vac=1s", Hard, ReasonNotInspection},
		{"journalctl --rot", Hard, ReasonNotInspection},
		{"journalctl --no-pag", Hard, ReasonNotInspection},
		{"dmesg --cle", Hard, ReasonNotInspection},
		{"grep -f /tmp/p /var/log/syslog", Hard, ReasonNotInspection},
		{"grep -r x /etc", Hard, ReasonNotInspection},
		{"ls -la --color=always /etc", Hard, ReasonNotInspection},
		{"cat -", Hard, ReasonNotInspection},
		{"cat -- /etc/hosts", Hard, ReasonNotInspection},
		{"tail -n5 /var/log/syslog", Approval, ReasonFileRead},
		{"tail -qn 5 /var/log/syslog", Hard, ReasonNotInspection},
		// Shifted verbs.
		{"systemctl -H host stop x", Hard, ReasonNotInspection},
		{"systemctl --root=/ stop x", Hard, ReasonNotInspection},
		{"systemctl -t service stop x", Hard, ReasonNotInspection},
		{"systemctl --no-pager status ssh", Hard, ReasonNotInspection},
		{"systemctl status --no-pager -l ssh", Approval, ReasonArguments},
		{"docker -H tcp://10.0.0.9:2375 ps", Hard, ReasonNotInspection},
		{"docker --context x ps", Hard, ReasonNotInspection},
		{"docker ps --format x", Hard, ReasonNotInspection},
		{"ip -s link", Hard, ReasonNotInspection},
		{"ip -6 r", Hard, ReasonNotInspection},
		{"ip -b /tmp/x", Hard, ReasonNotInspection},
		{"ip -n ns1 link set eth0 down", Hard, ReasonNotInspection},
		{"ip link show -s", Hard, ReasonNotInspection},
		{"find /etc -name x", Hard, ReasonNotInspection},
	})
}

// TestLinuxRefusedPaths: an inspection command never reads a secret's
// file, nor a path that climbs (..) or starts from a home (~).
func TestLinuxRefusedPaths(t *testing.T) {
	for _, p := range []string{"/etc/shadow", "/etc/shadow-", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d/x",
		"/root", "/root/x", "~/.ssh/id_rsa", "~", "/home/u/.ssh/authorized_keys", ".ssh/known_hosts",
		"/var/lib/relais/x.db", "/etc/relais/config", "/proc/1/environ", "/proc/self/environ", "/proc/1/root/etc/passwd",
		"/tmp/id_rsa", "/tmp/id_ed25519.pub", "x.pem", "/etc/ssl/private/x.key", "/etc/../etc/shadow", "../x",
		"//etc/shadow", "/etc//shadow", "/etc/./shadow"} {
		checkLines(t, Linux, []lineCase{
			{"cat " + p, Hard, ReasonNotInspection},
			{"ls -la " + p, Hard, ReasonNotInspection},
			{"tail --lines=5 " + p, Hard, ReasonNotInspection},
		})
	}
	checkLines(t, Linux, []lineCase{
		{"cat /etc/hosts", Approval, ReasonFileRead},
		{"ls /var/log/apt", Approval, ReasonArguments},
	})
}

// TestLinuxReadableRoots: a path given to an inspection command is
// absolute, clean, under a readable root (/var/log, /etc, /proc, /sys,
// /tmp) and no part of it starts with a dot; relative paths, which
// resolve against the session's home, are hard, and so is a command that
// would read the home itself.
func TestLinuxReadableRoots(t *testing.T) {
	checkLines(t, Linux, []lineCase{
		{"cat .ssh/id_ed25519", Hard, ReasonNotInspection},
		{"cat .bash_history", Hard, ReasonNotInspection},
		{"cat notes.txt", Hard, ReasonNotInspection},
		{"tail -n 5 x", Hard, ReasonNotInspection},
		{"cat /home/u/notes", Hard, ReasonNotInspection},
		{"cat /usr/share/x", Hard, ReasonNotInspection},
		{"cat /dev/sda", Hard, ReasonNotInspection},
		{"cat /var/log/./syslog", Hard, ReasonNotInspection},
		{"cat /var/log/", Hard, ReasonNotInspection},
		{"cat /tmp/.x", Hard, ReasonNotInspection},
		{"cat /etc/.pwd.lock", Hard, ReasonNotInspection},
		{"cat /proc/kcore", Hard, ReasonNotInspection},
		{"cat /sys/firmware/x/mem", Hard, ReasonNotInspection},
		{"cat", Hard, ReasonNotInspection},
		{"ls", Hard, ReasonNotInspection},
		{"ls -la", Hard, ReasonNotInspection},
		{"du -sh", Hard, ReasonNotInspection},
		{"grep error", Hard, ReasonNotInspection},
		{"grep error x", Hard, ReasonNotInspection},
		{"grep -e error -e warn x", Hard, ReasonNotInspection},
		{"df -h x", Hard, ReasonNotInspection},

		{"cat /proc/meminfo", Approval, ReasonFileRead},
		{"cat /sys/class/net/eth0/operstate", Approval, ReasonFileRead},
		{"cat /var/log/syslog /etc/hosts", Approval, ReasonFileRead},
		{"grep -i error /var/log/syslog", Approval, ReasonFileRead},
		{"grep -e error /var/log/syslog", Approval, ReasonFileRead},
		{"ls /tmp", Hard, ReasonNotInspection},
		{"du -sh /var/log", Approval, ReasonArguments},
		{"df -h /var", Hard, ReasonNotInspection},
		{"df -h /var/log", Approval, ReasonArguments},
		{"df -i", Approval, ReasonArguments},
	})
}

// TestLinuxReadableFiles: under /proc, /sys and /etc only listed files
// are readable (a process's root, cwd or file descriptors reach any
// file); /var/log by regular names; /tmp not at all (a link there cannot
// be checked).
func TestLinuxReadableFiles(t *testing.T) {
	for _, p := range []string{"/proc/meminfo", "/proc/loadavg", "/proc/cpuinfo", "/proc/uptime", "/proc/stat",
		"/proc/version", "/proc/mounts", "/proc/net/dev", "/proc/net/route", "/proc/net/arp",
		"/sys/class/net/eth0/operstate", "/sys/class/net/enp3s0/speed", "/sys/class/net/eth0/carrier",
		"/sys/class/net/eth0/address", "/sys/class/net/eth0/mtu", "/etc/os-release", "/etc/hostname", "/etc/hosts",
		"/etc/resolv.conf", "/etc/timezone", "/etc/issue", "/var/log/syslog", "/var/log/nginx/error.log"} {
		checkLines(t, Linux, []lineCase{{"cat " + p, Approval, ReasonFileRead}})
	}
	for _, p := range []string{"/proc/1/root/root/x", "/proc/self/cwd/x", "/proc/1/fd/3", "/proc/self/fd/0", "/proc/net",
		"/proc/sys/kernel/hostname", "/proc", "/sys/class/net/eth0/statistics/rx_bytes", "/sys/class/net/../x",
		"/sys/kernel/x", "/sys", "/etc/passwd", "/etc/ssh/sshd_config", "/etc", "/etc/hosts.d/x", "/tmp", "/tmp/x",
		"/var/log/.x", "/var/log/a/.b", "/var/lib/x", "/var"} {
		checkLines(t, Linux, []lineCase{{"cat " + p, Hard, ReasonNotInspection}})
	}
	checkLines(t, Linux, []lineCase{
		{"ls /var/log", Approval, ReasonArguments},
		{"ls /etc", Hard, ReasonNotInspection},
		{"ls /proc", Hard, ReasonNotInspection},
	})
}

// TestLinuxPositionals: an inspection command takes words that are not
// options only where its entry says which (paths, a target, a unit, a
// container); ps only in exact forms, never printing environments.
func TestLinuxPositionals(t *testing.T) {
	checkLines(t, Linux, []lineCase{
		{"ps e", Hard, ReasonNotInspection},
		{"ps auxe", Hard, ReasonNotInspection},
		{"ps aux", Hard, ReasonNotInspection},
		{"ps -efe", Hard, ReasonNotInspection},
		{"ps -e e", Hard, ReasonNotInspection},
		{"ps -eo pid,environ", Hard, ReasonNotInspection},
		{"ps -eo pid,args e", Hard, ReasonNotInspection},
		{"ps -p 1 e", Hard, ReasonNotInspection},
		{"ps -ef", Approval, ReasonArguments},
		{"ps -eF", Approval, ReasonArguments},
		{"ps -eo pid,user,pcpu,pmem,comm", Approval, ReasonArguments},
		{"ps -p 1234", Approval, ReasonArguments},
		{"id root", Hard, ReasonNotInspection},
		{"id -u", Approval, ReasonArguments},
		{"who am i", Hard, ReasonNotInspection},
		{"ss -tln dst 10.0.0.9", Hard, ReasonNotInspection},
		{"ss -tln", Approval, ReasonArguments},
		{"free x", Hard, ReasonNotInspection},
		{"uptime x", Hard, ReasonNotInspection},
		{"uname x", Hard, ReasonNotInspection},
		{"nproc x", Hard, ReasonNotInspection},
		{"lsblk /dev/sda", Hard, ReasonNotInspection},
		{"df -h x", Hard, ReasonNotInspection},
		{"docker ps x", Hard, ReasonNotInspection},
		{"docker ps -a", Approval, ReasonArguments},
		{"docker logs", Hard, ReasonNotInspection},
		{"docker logs a b", Hard, ReasonNotInspection},
		{"docker logs --tail 50 web", Approval, ReasonArguments},
		{"systemctl status ssh.service", Approval, ReasonArguments},
		{"systemctl status ssh x/y", Hard, ReasonNotInspection},
		{"dig example.com", Approval, ReasonArguments},
		{"dig @10.0.0.1 example.com MX", Approval, ReasonArguments},
		{"dig -f x", Hard, ReasonNotInspection},
		{"dig example.com x/y", Hard, ReasonNotInspection},
		{"nslookup example.com 10.0.0.1", Approval, ReasonArguments},
		{"nslookup x/y", Hard, ReasonNotInspection},
		{"top -b -n 1", Hard, ReasonNotInspection},
		{"dmesg -T", Hard, ReasonNotInspection},
	})
}
