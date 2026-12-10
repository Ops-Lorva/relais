#!/usr/bin/env bash
# Tests deploy/install-lite.sh, the relais-agent-lite package, the guard of
# deploy/install.sh and deploy/tests/host-snapshot.sh in a disposable
# Ubuntu container (without systemd, without network):
#   - shellcheck of the lite scripts;
#   - install from a local package, the agent runs as relais;
#   - installation.json says lite, root:relais 0640;
#   - a second run changes nothing (host snapshot identical);
#   - pairing goes through the agent as relais, code on standard input;
#   - deploy/install.sh stops on the lite host before any step;
#   - only the expected differences between the snapshots before and after
#     install; purge brings the host back to the snapshot before;
#   - the missing tools: offline, a warning that does not hang; through a
#     fake apt-get, only the missing ones, non-interactive, without
#     recommends nor setuid dumpcap; a failure is a warning; --no-tools
#     only lists them; --uninstall leaves them;
#   - install-lite.sh refuses a host that has the full relais-agent.
#
#   deploy/tests/lite-container.sh
#
# Needs docker and bin/relais-agent-linux-amd64 (make agent, or
# CGO_ENABLED=0 GOOS=linux GOARCH=amd64 scripts/go build -o
# bin/relais-agent-linux-amd64 ./cmd/relais-agent). RELAIS_TEST_IMAGE
# chooses the image (default ubuntu:22.04).
set -euo pipefail

if [[ "${1:-}" != --in-container ]]; then
	root="$(cd "$(dirname "$0")/../.." && pwd)"
	[[ -x "$root/bin/relais-agent-linux-amd64" ]] || {
		echo "bin/relais-agent-linux-amd64 missing: run make agent" >&2
		exit 2
	}
	scripts=(deploy/install-lite.sh deploy/tests/host-snapshot.sh deploy/tests/lite-container.sh
		deploy/tests/package-lite.sh scripts/package-lite.sh
		deploy/lite/postinst deploy/lite/prerm deploy/lite/postrm)
	if command -v shellcheck >/dev/null; then
		(cd "$root" && shellcheck "${scripts[@]}")
	else
		docker run --rm --network none -v "$root:/mnt:ro" -w /mnt koalaman/shellcheck:stable "${scripts[@]}"
	fi
	echo "ok    shellcheck"
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT
	"$root/scripts/package-lite.sh" 1.4.0 amd64 "$root/bin/relais-agent-linux-amd64" "$work" >/dev/null
	exec docker run --rm --network none -v "$root:/src:ro" -v "$work:/debs:ro" "${RELAIS_TEST_IMAGE:-ubuntu:22.04}" \
		bash /src/deploy/tests/lite-container.sh --in-container
fi

ok() { printf 'ok    %s\n' "$1"; }
ko() {
	printf 'FAIL  %s\n' "$1" >&2
	[[ -f /tmp/out ]] && sed 's/^/    | /' /tmp/out >&2
	exit 1
}
# lite <args…>: runs install-lite.sh, output in /tmp/out.
lite() {
	local rc=0
	sh /src/deploy/install-lite.sh "$@" </dev/null >/tmp/out 2>&1 || rc=$?
	return "$rc"
}
deb=/debs/relais-agent-lite_1.4.0_amd64.deb
snap=/tmp/snap

sh /src/deploy/tests/host-snapshot.sh before "$snap" >/tmp/out 2>&1 || ko "host-snapshot.sh before"
ok "snapshot before"

# --- install -------------------------------------------------------------

started=$(date +%s)
lite --deb "$deb" --no-pair || ko "install-lite.sh --deb"
(($(date +%s) - started < 120)) || ko "offline install took $(($(date +%s) - started)) s"
grep -q 'warning: tools not installed' /tmp/out || ko "offline: no warning about the tools"
grep -q 'tools missing:.* nmap' /tmp/out || ko "offline: missing tools not listed"
[[ "$(dpkg-query -W -f='${Status}' relais-agent-lite)" == "install ok installed" ]] || ko "package not installed"
grep -q '"mode": "lite"' /etc/relais/installation.json || ko "installation.json without mode lite"
[[ "$(stat -c '%U:%G %a' /etc/relais/installation.json)" == "root:relais 640" ]] || ko "installation.json rights"
[[ "$(stat -c '%U:%G %a' /var/lib/relais)" == "relais:relais 700" ]] || ko "state folder rights"
[[ "$(getent passwd relais)" == *:/usr/sbin/nologin ]] || ko "relais account"
[[ "$(getent passwd relais-shell)" == *:/usr/sbin/nologin ]] || ko "relais-shell account"
[[ "$(id -nG relais)" == relais ]] || ko "relais in other groups: $(id -nG relais)"
[[ "$(id -nG relais-shell)" == relais-shell ]] || ko "relais-shell in other groups"
! getent passwd tech >/dev/null || ko "tech account created"
grep -q 'missing' /tmp/out || ko "missing tools not listed"
ok "installed from a local package"

sh /src/deploy/tests/host-snapshot.sh after "$snap" >/dev/null 2>&1 || ko "host-snapshot.sh after"
cp -a "$snap/after" /tmp/first
lite --deb "$deb" --no-pair || ko "second run"
grep -q 'already installed' /tmp/out || ko "second run reinstalled the package"
sh /src/deploy/tests/host-snapshot.sh after "$snap" >/dev/null 2>&1 || ko "host-snapshot.sh after (2)"
diff -r /tmp/first "$snap/after" >/tmp/out 2>&1 || ko "second run changed the host"
ok "second run changes nothing"

# Only the package, its accounts, its folders, the .wants folders of its
# units and the dpkg journal.
sh /src/deploy/tests/host-snapshot.sh diff "$snap" >/tmp/diff 2>&1 || true
unexpected=$(grep -E '^[+-][^+-]' /tmp/diff |
	grep -Ev 'relais|^[+-]/etc/(passwd|group|shadow|gshadow|subuid|subgid)-?$|/var/lib/dpkg|^\+/etc/systemd/system/[a-z.-]+\.wants 755 root:root$' || true)
[[ -z "$unexpected" ]] || {
	printf '%s\n' "$unexpected" >/tmp/out
	ko "unexpected host differences after install"
}
grep -q '^+relais-agent-lite' /tmp/diff || ko "package missing from the snapshot diff"
ok "only expected differences after install"

# --- pairing -------------------------------------------------------------

rc=0
RELAIS_PAIRING_CODE=K7Q4-9MZT sh /src/deploy/install-lite.sh --deb "$deb" --hub http://127.0.0.1:9 --insecure-http \
	</dev/null >/tmp/out 2>&1 || rc=$?
[[ $rc != 0 ]] || ko "pairing with an unreachable hub succeeded"
grep -q '127.0.0.1:9' /tmp/out || ko "pairing did not reach the agent"
! grep -q 'K7Q4-9MZT' /tmp/out || ko "pairing code shown"
[[ ! -e /var/lib/relais/agent.json ]] || ko "agent.json written"
ok "pairing runs the agent, code never shown"

# --- full installer refused -------------------------------------------------

rc=0
sh /src/deploy/install.sh --deb /debs/none.deb --non-interactif </dev/null >/tmp/out 2>&1 || rc=$?
[[ $rc != 0 ]] || ko "install.sh ran on a lite host"
grep -q 'relais-agent-lite' /tmp/out || ko "install.sh refusal without reason"
! grep -q '\[1/8\]' /tmp/out || ko "install.sh started a step"
ok "install.sh refused on a lite host"

# --- purge ---------------------------------------------------------------

lite --uninstall || ko "install-lite.sh --uninstall"
[[ "$(dpkg-query -W -f='${Status}' relais-agent-lite 2>/dev/null || true)" != *" installed" ]] || ko "package still installed"
! getent passwd relais >/dev/null || ko "relais account left"
! getent passwd relais-shell >/dev/null || ko "relais-shell account left"
! getent group relais >/dev/null || ko "relais group left"
[[ ! -e /var/lib/relais && ! -e /etc/relais && ! -e /var/lib/relais-lite ]] || ko "folders left"
grep -qi 'revoke' /tmp/out || ko "no reminder to revoke the box"
grep -q 'network tools .* left in place' /tmp/out || ko "uninstall does not say the tools stay"
sh /src/deploy/tests/host-snapshot.sh after "$snap" >/dev/null 2>&1 || ko "host-snapshot.sh after purge"
sh /src/deploy/tests/host-snapshot.sh diff "$snap" >/tmp/diff 2>&1 || true
unexpected=$(grep -E '^[+-][^+-]' /tmp/diff | grep -Ev '/var/lib/dpkg|^[+-]/etc/(passwd|group|shadow|gshadow|subuid|subgid)-?$' || true)
[[ -z "$unexpected" ]] || {
	printf '%s\n' "$unexpected" >/tmp/out
	ko "purge left differences"
}
ok "purge brings the host back"

# installation.json alone (package removed by hand) is enough to stop
# install.sh.
mkdir -p /etc/relais
printf '{"mode": "lite"}\n' >/etc/relais/installation.json
rc=0
sh /src/deploy/install.sh --deb /debs/none.deb --non-interactif </dev/null >/tmp/out 2>&1 || rc=$?
if [[ $rc == 0 ]] || ! grep -q 'lite' /tmp/out || grep -q '\[1/8\]' /tmp/out; then
	ko "install.sh ran with installation.json lite"
fi
rm -r /etc/relais
ok "install.sh refused with installation.json lite alone"

# The lite installer only removes what it created: an existing relais
# account stays.
useradd --system --no-create-home --shell /usr/sbin/nologin relais
lite --deb "$deb" --no-pair || ko "install with an existing relais account"
lite --uninstall || ko "uninstall with an existing relais account"
getent passwd relais >/dev/null || ko "existing relais account removed"
userdel relais
ok "an account that existed before is kept"

# --- tools ---------------------------------------------------------------

# A fake apt-get, ahead of the real one in PATH: it records its arguments
# and, on install, puts a stub of each requested package's tool in
# /usr/local/bin (or fails if /tmp/apt-fails exists).
cat >/usr/local/sbin/apt-get <<'EOF'
#!/bin/sh
printf 'DEBIAN_FRONTEND=%s %s\n' "${DEBIAN_FRONTEND:-}" "$*" >>/tmp/apt-args
case " $* " in
*" install "*)
	if [ -e /tmp/apt-fails ]; then
		echo "E: Unable to locate package nmap"
		exit 100
	fi
	for a in "$@"; do
		case "$a" in
		iputils-ping) t=ping ;;
		tshark) t=dumpcap ;;
		nmap | traceroute) t=$a ;;
		*) continue ;;
		esac
		printf '#!/bin/sh\n' >"/usr/local/bin/$t"
		chmod 755 "/usr/local/bin/$t"
	done
	;;
esac
exit 0
EOF
chmod 755 /usr/local/sbin/apt-get

rm -f /tmp/apt-args
lite --deb "$deb" --no-pair --no-tools || ko "install --no-tools"
[[ ! -e /tmp/apt-args ]] || ko "--no-tools ran apt-get"
grep -q 'tools missing (--no-tools' /tmp/out || ko "--no-tools: missing tools not listed"
ok "--no-tools only lists the missing tools"

touch /tmp/apt-fails
lite --deb "$deb" --no-pair || ko "install failed with the tools"
grep -q 'warning: tools not installed' /tmp/out || ko "failed tools: no warning"
grep -q 'Unable to locate package' /tmp/out || ko "failed tools: apt's reason not shown"
grep -q 'tools missing:.* dumpcap' /tmp/out || ko "failed tools: missing tools not listed"
[[ "$(dpkg-query -W -f='${Status}' relais-agent-lite)" == "install ok installed" ]] || ko "package not installed"
rm /tmp/apt-fails
ok "a failed tools install is a warning"

rm -f /tmp/apt-args
lite --deb "$deb" --no-pair || ko "install with the tools"
install=$(grep ' install ' /tmp/apt-args) || ko "apt-get install not run"
for w in DEBIAN_FRONTEND=noninteractive -y --no-install-recommends nmap tshark traceroute iputils-ping; do
	[[ " $install " == *" $w "* ]] || ko "apt-get install without $w: $install"
done
grep -q '^Value: false$' <<<"$(grep -A 3 '^Name: wireshark-common/install-setuid$' /var/cache/debconf/config.dat)" ||
	ko "wireshark-common/install-setuid not preseeded to false"
grep -q 'tools installed: .*nmap' /tmp/out || ko "installed tools not listed"
grep -q 'tools: ping, traceroute, nmap, dumpcap present' /tmp/out || ko "tools not found after install"
ok "missing tools installed with apt-get, no setuid dumpcap"

rm -f /tmp/apt-args /usr/local/bin/nmap
lite --deb "$deb" --no-pair || ko "install with one tool missing"
install=$(grep ' install ' /tmp/apt-args) || ko "apt-get install not run for nmap"
[[ "$install" == *" nmap" && "$install" != *tshark* ]] || ko "not only the missing tool requested: $install"
rm -f /tmp/apt-args
lite --deb "$deb" --no-pair || ko "install with all tools present"
[[ ! -e /tmp/apt-args ]] || ko "apt-get run with all tools present"
ok "only missing tools are requested"

lite --uninstall || ko "uninstall with the tools"
grep -q 'network tools .* left in place' /tmp/out || ko "uninstall does not say the tools stay"
[[ -x /usr/local/bin/dumpcap ]] || ko "uninstall removed a tool"
rm /usr/local/sbin/apt-get /usr/local/bin/ping /usr/local/bin/traceroute /usr/local/bin/nmap /usr/local/bin/dumpcap
ok "uninstall leaves the tools"

# --- full agent present --------------------------------------------------

mkdir -p /tmp/fake/DEBIAN
printf 'Package: relais-agent\nVersion: 1.0.0\nArchitecture: all\nMaintainer: test <t@example.com>\nDescription: fake\n' >/tmp/fake/DEBIAN/control
dpkg-deb --build /tmp/fake /tmp/fake.deb >/dev/null
dpkg -i /tmp/fake.deb >/dev/null
rc=0
lite --deb "$deb" --no-pair || rc=$?
[[ $rc != 0 ]] || ko "install-lite.sh ran next to the full agent"
grep -q 'relais-agent' /tmp/out || ko "refusal without reason"
[[ "$(dpkg-query -W -f='${Status}' relais-agent-lite 2>/dev/null || true)" != *" installed" ]] || ko "lite package installed next to the full one"
ok "refused next to the full agent"
