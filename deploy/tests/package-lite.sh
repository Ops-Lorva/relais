#!/usr/bin/env bash
# Tests the relais-agent-lite package, without installing it:
#   - exact list of the files it ships (binary, three units, nothing else);
#   - nothing under /etc/ssh, /etc/sudoers.d, /etc/apt, polkit, udev or
#     modules-load.d;
#   - control fields: Depends passwd only, Conflicts/Replaces relais-agent,
#     Recommends the network tools;
#   - maintainer scripts: valid sh, touching no other service, no network,
#     firewall, sshd or sudoers, and purging only what postinst created;
#   - units: lite subcommand, unprivileged users, at most CAP_NET_RAW for
#     the agent and none for the shell, no directive newer than systemd
#     249, and systemd-analyze verify when it is available.
#
#   deploy/tests/package-lite.sh [binary]
#
# Without a binary, a stub stands in for it: only the package is tested.
# Needs dpkg-deb.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail=0
check() {
	# check <description> <command…>
	local what=$1
	shift
	if "$@"; then
		printf 'ok   %s\n' "$what"
	else
		printf 'FAIL %s\n' "$what"
		fail=1
	fi
}

binary=${1:-}
[[ -z "$binary" ]] || binary=$(realpath "$binary")
if [[ -z "$binary" ]]; then
	binary=$work/relais-agent
	printf '#!/bin/sh\nexit 0\n' >"$binary"
	chmod 0755 "$binary"
fi

deb=$("$root/scripts/package-lite.sh" 1.4.0 amd64 "$binary" "$work/dist")
[[ -f "$deb" ]] || {
	echo "no package built" >&2
	exit 1
}
check "package name" test "$(basename "$deb")" = relais-agent-lite_1.4.0_amd64.deb

# Files (not directories) shipped, in order.
dpkg-deb --fsys-tarfile "$deb" | tar -t | sed 's|^\./|/|' | grep -v '/$' | LC_ALL=C sort >"$work/files"
cat >"$work/expected" <<'EOF'
/usr/bin/relais-agent
/usr/lib/systemd/system/relais-agent-lite.service
/usr/lib/systemd/system/relais-shell.socket
/usr/lib/systemd/system/relais-shell@.service
EOF
check "exact file list" diff -u "$work/expected" "$work/files"
forbidden='^/etc/(ssh|sudoers\.d|apt)/|/polkit-1/|/udev/|/modules-load\.d/'
check "nothing under ssh, sudoers, apt, polkit, udev, modules-load.d" \
	bash -c "! dpkg-deb --fsys-tarfile '$deb' | tar -t | sed 's|^\./|/|' | grep -Eq '$forbidden'"
check "no conffile" bash -c "! dpkg-deb --ctrl-tarfile '$deb' | tar -t | grep -q conffiles"

# Control fields.
field() { dpkg-deb --field "$deb" "$1"; }
check "Package" test "$(field Package)" = relais-agent-lite
check "Depends: passwd only" test "$(field Depends)" = passwd
check "Conflicts: relais-agent" test "$(field Conflicts)" = relais-agent
check "Replaces: relais-agent" test "$(field Replaces)" = relais-agent
check "Recommends: the network tools" test "$(field Recommends)" = "nmap, tshark, traceroute, iputils-ping"
check "no Suggests" test -z "$(field Suggests)"

# Maintainer scripts.
mkdir -p "$work/control"
dpkg-deb --control "$deb" "$work/control"
for s in postinst prerm postrm; do
	check "$s present and executable" test -x "$work/control/$s"
	check "$s is valid sh" sh -n "$work/control/$s"
	check "$s touches no other service, network, firewall, sshd or sudoers" \
		bash -c "! grep -Ev '^[[:space:]]*#' '$work/control/$s' | grep -Eq 'ssh\.service|[[:space:]]reload[[:space:]]|udevadm|nmcli|nft |hostnamectl|timedatectl|sudoers|polkit|usermod|gpasswd|apt-get|sysctl|modprobe'"
done
check "postinst creates only relais and relais-shell" \
	bash -c "test \"\$(grep -Eo 'add_user [a-z-]+' '$work/control/postinst' | sort -u | tr '\n' ' ')\" = 'add_user relais add_user relais-shell '"
check "postinst enables only its own units" \
	grep -Eq '^UNITS="relais-shell\.socket relais-agent-lite\.service"$' "$work/control/postinst"
check "postrm removes accounts only behind a marker" \
	bash -c "grep -B2 'userdel' '$work/control/postrm' | grep -q 'created'"

# Units.
u=$work/units
mkdir -p "$u"
dpkg-deb --fsys-tarfile "$deb" | tar -x -C "$u" ./usr/lib/systemd/system
units=$u/usr/lib/systemd/system
agent=$units/relais-agent-lite.service
shell=$units/relais-shell@.service
check "agent runs the lite subcommand" grep -qx 'ExecStart=/usr/bin/relais-agent lite' "$agent"
check "agent runs as relais" grep -qx 'User=relais' "$agent"
check "shell runs as relais-shell" grep -qx 'User=relais-shell' "$shell"
check "agent: CAP_NET_RAW at most" grep -qx 'CapabilityBoundingSet=CAP_NET_RAW' "$agent"
check "shell: no capability" grep -qx 'CapabilityBoundingSet=' "$shell"
check "shell: no ambient capability" bash -c "! grep -q '^AmbientCapabilities' '$shell'"
for f in "$agent" "$shell"; do
	n=$(basename "$f")
	check "$n: NoNewPrivileges" grep -qx 'NoNewPrivileges=yes' "$f"
	check "$n: ProtectSystem=strict" grep -qx 'ProtectSystem=strict' "$f"
	check "$n: loopback denied" grep -qx 'IPAddressDeny=localhost' "$f"
	check "$n: systemd resolver allowed" grep -qx 'IPAddressAllow=127.0.0.53 127.0.0.54' "$f"
	check "$n: controller data hidden" grep -q '^InaccessiblePaths=.*-/var/lib/unifi .*-/var/lib/mongodb' "$f"
	check "$n: memory capped" grep -q '^MemoryMax=' "$f"
	check "$n: tasks capped" grep -q '^TasksMax=' "$f"
	check "$n: CPU capped" grep -q '^CPUQuota=' "$f"
done
check "agent: Restart=on-failure with a start limit" \
	bash -c "grep -qx 'Restart=on-failure' '$agent' && grep -q '^StartLimitIntervalSec=' '$agent' && grep -q '^StartLimitBurst=' '$agent'"
check "socket: unix only" bash -c "! grep -E '^Listen(Stream|Datagram)=' '$units/relais-shell.socket' | grep -qv '=/run/'"
# Directives newer than systemd 249 (Ubuntu 22.04) must not be relied on.
newer='^(RestrictNetworkInterfaces|PrivatePIDs|ProtectHostname=private|MemoryKSM|ProtectControlGroups=(private|strict)|PrivateUsers=(identity|full)|NFTSet|SocketBindDeny|SocketBindAllow|ExtensionDirectories|MountImages|RootEphemeral|ImportCredential|SetLoginEnvironment)'
check "no directive newer than systemd 249" bash -c "! grep -Eh '$newer' '$units'/*"
if command -v systemd-analyze >/dev/null; then
	# verify wants an executable at ExecStart: a copy of the units points to
	# the binary under test instead of /usr/bin/relais-agent.
	v=$work/verify
	mkdir -p "$v"
	for f in "$agent" "$units/relais-shell.socket" "$shell"; do
		sed "s|^ExecStart=/usr/bin/relais-agent|ExecStart=$binary|" "$f" >"$v/$(basename "$f")"
	done
	out=$(cd "$v" && systemd-analyze verify relais-agent-lite.service relais-shell.socket relais-shell@.service 2>&1 || true)
	# Unknown users only exist once postinst has run.
	out=$(printf '%s\n' "$out" | grep -v -e 'Failed to resolve user' -e 'Failed to resolve group' -e '^$' || true)
	check "systemd-analyze verify ($(systemd-analyze --version | head -n 1))" test -z "$out"
	[[ -z "$out" ]] || printf '%s\n' "$out"
else
	echo "skip systemd-analyze verify: not installed"
fi

exit "$fail"
