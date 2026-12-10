#!/bin/sh
# Snapshot of what a lite agent must not change on its host, for the test
# protocol of docs/en/lite-install.md:
#
#   deploy/tests/host-snapshot.sh before <dir>   # before installing
#   deploy/tests/host-snapshot.sh after <dir>    # after install, reboot, purge…
#   deploy/tests/host-snapshot.sh diff <dir>     # exit 1 if they differ
#
# Read-only on the host: it only writes under <dir>. A missing command is
# noted in the snapshot, never an error. Run as root to see everything
# (nft, sshd -T, iptables-save); values that move on their own (counters,
# lifetimes, clocks, PIDs) are filtered out.
set -u

die() {
	printf 'host-snapshot.sh: %s\n' "$*" >&2
	exit 2
}

[ $# -eq 2 ] || die "usage: host-snapshot.sh before|after|diff <dir>"
PHASE=$1
DIR=$2

# Configuration folders listed and hashed.
CONFIG_DIRS="/etc/sudoers.d /etc/ssh/sshd_config.d /etc/apt/sources.list.d /etc/apt/apt.conf.d
/etc/polkit-1 /usr/share/polkit-1/rules.d /etc/udev/rules.d /usr/lib/udev/rules.d
/etc/modules-load.d /usr/lib/modules-load.d /etc/systemd/system /etc/relais /var/lib/relais-lite"

# run <file> <command…>: output of the command, or a note if it is absent.
run() {
	_file=$1
	shift
	if command -v "$1" >/dev/null 2>&1; then
		"$@" >"$OUT/$_file" 2>&1 || true
	else
		printf '(%s not installed)\n' "$1" >"$OUT/$_file"
	fi
}

# filter <file> <sed script>: rewrites the file through sed.
filter() {
	sed -E "$2" "$OUT/$1" >"$OUT/$1.tmp" && mv "$OUT/$1.tmp" "$OUT/$1"
}

snapshot() {
	OUT=$DIR/$PHASE
	mkdir -p "$OUT" || die "cannot write $OUT"
	rm -f "$OUT"/*.txt

	# Network.
	run 10-ip-addr.txt ip -d address
	filter 10-ip-addr.txt 's/(valid|preferred)_lft [^ ]+/\1_lft -/g; s/([a-z_]+_timer) +[0-9.]+/\1 -/g'
	run 11-ip-route.txt ip route show table all
	filter 11-ip-route.txt 's/ expires [0-9]+sec//; s/ age [0-9]+sec//'
	run 12-ip-rule.txt ip rule
	run 13-nft.txt nft list ruleset
	filter 13-nft.txt 's/counter packets [0-9]+ bytes [0-9]+/counter/g'
	run 14-iptables.txt iptables-save
	filter 14-iptables.txt '/^#/d; s/\[[0-9]+:[0-9]+\]/[-]/g'
	run 15-listening.txt ss -tulpnH
	filter 15-listening.txt 's/pid=[0-9]+,//g; s/fd=[0-9]+//g'
	sort -o "$OUT/15-listening.txt" "$OUT/15-listening.txt"

	# Name, time, SSH server.
	{
		hostname 2>&1
		cat /etc/hostname /etc/hosts 2>&1
	} >"$OUT/20-hostname.txt"
	run 21-hostnamectl.txt hostnamectl status
	filter 21-hostnamectl.txt '/Boot ID|Machine ID|Firmware Age/d'
	run 22-timedatectl.txt timedatectl show
	filter 22-timedatectl.txt '/^(TimeUSec|RTCTimeUSec|NTPSynchronized)=/d'
	run 23-sshd.txt sshd -T
	if [ -x /usr/sbin/sshd ] && ! command -v sshd >/dev/null 2>&1; then
		/usr/sbin/sshd -T >"$OUT/23-sshd.txt" 2>&1 || true
	fi

	# Services and packages.
	run 30-enabled-units.txt systemctl list-unit-files --state=enabled --no-legend --no-pager
	run 31-running-services.txt systemctl list-units --type=service --state=running --no-legend --no-pager
	filter 31-running-services.txt '/^ *(user@|session-)/d'
	# shellcheck disable=SC2016 # dpkg-query format, not shell
	run 32-packages.txt dpkg-query -W -f='${Package} ${Version} ${Status}\n'
	sort -o "$OUT/32-packages.txt" "$OUT/32-packages.txt"

	# Kernel parameters, without those that move on their own.
	run 40-sysctl.txt sysctl -a
	filter 40-sysctl.txt '/^(kernel\.random\.|kernel\.ns_last_pid|kernel\.pty\.nr|fs\.(dentry-state|inode-nr|inode-state|file-nr|aio-nr|quota\.)|net\.netfilter\.nf_conntrack_count|vm\.stat_|kernel\.sched_|dev\.cdrom\.info|fs\.binfmt_misc\.)/d'
	sort -o "$OUT/40-sysctl.txt" "$OUT/40-sysctl.txt"
	run 41-lsmod.txt lsmod
	awk 'NR > 1 { print $1 }' "$OUT/41-lsmod.txt" | sort >"$OUT/41-lsmod.tmp" && mv "$OUT/41-lsmod.tmp" "$OUT/41-lsmod.txt"

	# Accounts.
	run 50-passwd.txt getent passwd
	run 51-group.txt getent group

	# Configuration folders: paths, rights and contents.
	for _d in $CONFIG_DIRS; do
		if [ -e "$_d" ]; then
			find "$_d" -xdev -printf '%p %m %u:%g\n' 2>&1 | sort
			find "$_d" -xdev -type f -exec sha256sum {} + 2>&1 | sort -k 2
		else
			printf '(%s absent)\n' "$_d"
		fi
	done >"$OUT/60-config-dirs.txt"

	# Files of /etc changed since the snapshot before.
	if [ "$PHASE" = before ]; then
		: >"$DIR/marker"
		: >"$OUT/70-etc-newer.txt"
	else
		find /etc -xdev -newer "$DIR/marker" ! -type d 2>/dev/null | sort >"$OUT/70-etc-newer.txt"
	fi
	printf 'snapshot %s: %s\n' "$PHASE" "$OUT"
}

case "$PHASE" in
before | after) snapshot ;;
diff)
	[ -d "$DIR/before" ] && [ -d "$DIR/after" ] || die "$DIR/before and $DIR/after expected"
	diff -ru "$DIR/before" "$DIR/after"
	;;
*) die "unknown phase $PHASE (before, after, diff)" ;;
esac
