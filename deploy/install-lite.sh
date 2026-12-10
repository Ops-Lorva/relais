#!/bin/sh
# Installs or upgrades the lite Relais agent (relais-agent-lite) on a server
# that already has another job, a UniFi controller for instance: Debian 12
# or 13, Ubuntu 22.04, 24.04 or 26.04, amd64 or arm64. Run as root:
#
#   curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-X.Y.Z/deploy/install-lite.sh \
#     | sudo RELAIS_PAIRING_CODE=XXXX-XXXX sh -s -- --hub https://relais.example.com
#
# It changes nothing else on the host: no network, firewall, host name,
# time zone, SSH server, sudo or APT configuration. The only other packages
# it installs are the network tools the agent runs (nmap, tshark,
# traceroute, iputils-ping), the missing ones, through apt, without
# recommends and without a setuid capture helper; --no-tools only lists
# them. By default the package is downloaded from the GitHub Release and
# authenticated by the signed index of the Relais APT repository (key
# fingerprint pinned below), then installed with dpkg, without declaring
# any APT source; --apt-source declares the repository instead, for
# upgrades through apt.
#
# Run again, it changes nothing that is already in place. The pairing code
# is never displayed and reaches the agent on its standard input; prefer
# RELAIS_PAIRING_CODE to --code, which ps shows. Reference:
# docs/en/lite-install.md.
#
# Testing: RELAIS_INSTALL_APT overrides the APT repository URL,
# RELAIS_INSTALL_DEPOT the Releases one, RELAIS_INSTALL_RELEASES the one of
# the Releases list (GitHub API).
set -eu

GITHUB_REPO=Ops-Lorva/relais
DEPOT="${RELAIS_INSTALL_DEPOT:-https://github.com/$GITHUB_REPO/releases/download}"
RELEASES="${RELAIS_INSTALL_RELEASES:-https://api.github.com/repos/$GITHUB_REPO/releases?per_page=100}"
APT="${RELAIS_INSTALL_APT:-https://ops-lorva.github.io/relais/apt}"
# Fingerprint of the APT repository signing key (deploy/apt/relais.asc), the
# same as deploy/install.sh.
APT_FINGERPRINT=C1E6F249803D71AE53EF48984CD4905480CADF3A
APT_KEY=/etc/apt/keyrings/relais.asc
APT_SOURCES=/etc/apt/sources.list.d/relais.sources
PACKAGE=relais-agent-lite
BINARY=/usr/bin/relais-agent
STATE=/var/lib/relais
INSTALLATION=/etc/relais/installation.json
SERVICE=relais-agent-lite.service
USER_AGENT=relais

usage() {
	cat <<'EOF'
Usage: install-lite.sh [options]

Package
  --deb <file>           install this local package (offline, tests)
  --version <X.Y.Z>      agent version (default: the latest agent-* Release)
  --apt-source           declare the Relais APT repository and install through
                         apt (later upgrades: apt-get install relais-agent-lite);
                         default: no APT source, package checked and installed
                         with dpkg

Pairing
  --hub <url>            hub URL (https://relais.example.com)
  --code <code>          pairing code (Boxes → Add in the hub); default: the
                         RELAIS_PAIRING_CODE environment variable
  --hostname <name>      name announced to the hub (default: the host's;
                         the host name itself is never changed)
  --no-pair              do not pair (later: run again with --hub)
  --repair               pair again even if already paired
  --insecure-http        accept a hub over http:// (test bench: code and token
                         travel in clear); or RELAIS_INSECURE_HTTP=1

Tools
  --no-tools             do not install the missing network tools (nmap,
                         tshark, traceroute, iputils-ping), only list them

Other
  --uninstall            purge the package: its state, /etc/relais and the
                         accounts it created; revoke the box in the hub too;
                         the network tools stay
  -h, --help             this help
EOF
}

step() { printf '\n[%s] %s\n' "$1" "$2"; }
info() { printf '      %s\n' "$*"; }
warn() { printf '      warning: %s\n' "$*"; }
die() {
	printf '\nFAILED: %s\n' "$*" >&2
	exit 1
}

# --- options -------------------------------------------------------------

HUB=
CODE=${RELAIS_PAIRING_CODE:-}
HOSTNAME_ANNOUNCED=
VERSION=
LOCAL_DEB=
APT_SOURCE=0
NO_PAIR=0
REPAIR=0
HTTP_ALLOWED=0
[ "${RELAIS_INSECURE_HTTP:-}" = 1 ] && HTTP_ALLOWED=1
UNINSTALL=0
NO_TOOLS=0

need_value() {
	[ $# -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"
}

read_options() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--hub) need_value "$@"; HUB=$2; shift ;;
		--hub=*) HUB=${1#*=} ;;
		--code) need_value "$@"; CODE=$2; shift ;;
		--code=*) CODE=${1#*=} ;;
		--hostname) need_value "$@"; HOSTNAME_ANNOUNCED=$2; shift ;;
		--hostname=*) HOSTNAME_ANNOUNCED=${1#*=} ;;
		--version) need_value "$@"; VERSION=$2; shift ;;
		--version=*) VERSION=${1#*=} ;;
		--deb) need_value "$@"; LOCAL_DEB=$2; shift ;;
		--deb=*) LOCAL_DEB=${1#*=} ;;
		--apt-source) APT_SOURCE=1 ;;
		--no-pair) NO_PAIR=1 ;;
		--repair) REPAIR=1 ;;
		--insecure-http) HTTP_ALLOWED=1 ;;
		--uninstall) UNINSTALL=1 ;;
		--no-tools) NO_TOOLS=1 ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "unknown option: $1" ;;
		esac
		shift
	done
	VERSION=${VERSION#agent-}
	VERSION=${VERSION#v}
}

# matches <value> <extended regex>: the whole value matches.
matches() {
	printf '%s\n' "$1" | grep -Eqx -- "$2"
}

# check_hub <url>: https://, or http:// with --insecure-http.
check_hub() {
	case "$1" in
	https://*) ;;
	http://*)
		[ "$HTTP_ALLOWED" = 1 ] ||
			die "hub over http:// refused: https:// expected ($1); --insecure-http for a test bench, the code and the token would travel in clear"
		;;
	*) die "the hub URL must start with https:// : $1" ;;
	esac
}

check_options() {
	[ -z "$VERSION" ] || matches "$VERSION" '[0-9]+\.[0-9]+\.[0-9]+' || die "--version: X.Y.Z expected ($VERSION)"
	[ -z "$HOSTNAME_ANNOUNCED" ] || matches "$HOSTNAME_ANNOUNCED" '[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?' ||
		die "--hostname: lower case letters, digits, dots and dashes ($HOSTNAME_ANNOUNCED)"
	[ -z "$HUB" ] || check_hub "$HUB"
	if [ -n "$LOCAL_DEB" ]; then
		[ -f "$LOCAL_DEB" ] || die "--deb: $LOCAL_DEB not found"
		[ "$APT_SOURCE" = 0 ] || die "--deb and --apt-source exclude each other"
	fi
}

# --- utilities -----------------------------------------------------------

TMP=
cleanup() {
	if [ -n "$TMP" ]; then
		rm -rf "$TMP"
	fi
}

has_systemd() {
	command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]
}

is_paired() {
	[ -s "$STATE/agent.json" ]
}

# package_status <package>: "<version> <status>", empty if unknown.
package_status() {
	dpkg-query -W -f='${Version} ${Status}' "$1" 2>/dev/null || true
}

is_installed() {
	case "$(package_status "$1")" in
	*" installed" | *" unpacked" | *" half-installed" | *" half-configured" | *" triggers-awaited" | *" triggers-pending")
		return 0
		;;
	esac
	return 1
}

download() {
	curl -fsSL --retry 3 --connect-timeout 15 -o "$2" "$1"
}

# install_if_changed <source> <target> <mode> <owner:group>: installs the
# file if it differs; returns 0 if it was installed.
install_if_changed() {
	if [ -e "$2" ] && cmp -s "$1" "$2"; then
		return 1
	fi
	install -m "$3" -o "${4%%:*}" -g "${4##*:}" "$1" "$2"
}

# os_field <variable>: reads a variable from /etc/os-release.
os_field() {
	(
		# shellcheck disable=SC1091
		. /etc/os-release
		eval "printf '%s' \"\${$1:-}\""
	)
}

# latest_version: latest published agent-X.Y.Z Release (not the hub-* ones).
latest_version() {
	_v=
	if curl -fsSL --connect-timeout 15 -H 'Accept: application/vnd.github+json' \
		-o "$TMP/releases.json" "$RELEASES" 2>/dev/null; then
		_v=$(tr ',{}' '[\n*]' <"$TMP/releases.json" |
			sed -n 's/^[[:space:]]*"tag_name":[[:space:]]*"agent-\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)"[[:space:]]*$/\1/p' |
			sort -V | tail -n 1)
	fi
	printf '%s' "$_v"
}

# --- uninstall -----------------------------------------------------------

uninstall() {
	step 1/1 "Package $PACKAGE"
	if [ -n "$(package_status "$PACKAGE")" ]; then
		dpkg --purge "$PACKAGE" >"$TMP/dpkg.log" 2>&1 || {
			sed 's/^/      /' "$TMP/dpkg.log" >&2
			die "dpkg --purge $PACKAGE failed"
		}
		info "package purged: its state, /etc/relais and the accounts it created are gone"
	else
		info "package already absent"
	fi
	if [ -e "$APT_SOURCES" ]; then
		info "APT source still declared (--apt-source): $APT_SOURCES, key $APT_KEY"
	fi
	info "network tools (nmap, tshark, traceroute, iputils-ping) left in place: the host may use them"
	printf '\nAlso revoke the box in the hub (Boxes → the box → Revoke): its token was\n'
	printf 'removed from this host, but the hub still lists it.\n'
}

# --- installation --------------------------------------------------------

check_system() {
	step 1/5 "System"
	[ -r /etc/os-release ] || die "/etc/os-release missing: unknown system"
	_id=$(os_field ID)
	_ver=$(os_field VERSION_ID)
	_name=$(os_field PRETTY_NAME)
	case "$_id $_ver" in
	"debian 12" | "debian 13" | "ubuntu 22.04" | "ubuntu 24.04" | "ubuntu 26.04") ;;
	*) die "${_name:-$_id $_ver} not supported: Debian 12 or 13, Ubuntu 22.04, 24.04 or 26.04 expected" ;;
	esac
	info "system: ${_name:-$_id $_ver}"

	_arch=$(dpkg --print-architecture 2>/dev/null || uname -m)
	case "$_arch" in
	amd64 | x86_64) ARCH=amd64 ;;
	arm64 | aarch64) ARCH=arm64 ;;
	*) die "architecture $_arch not supported (amd64, arm64)" ;;
	esac
	info "architecture: $ARCH"

	# The full agent takes over the host's network, firewall and sshd: it
	# has no place on a shared host, and both share files.
	if is_installed relais-agent; then
		die "the full relais-agent package is installed: this host is a Relais box, not a shared host (remove relais-agent first)"
	fi
	command -v runuser >/dev/null 2>&1 || die "runuser missing (util-linux)"
	if has_systemd; then
		info "systemd: present"
	else
		warn "systemd missing: the agent will not start by itself"
	fi
	if [ -z "$LOCAL_DEB" ]; then
		_missing=
		for _c in curl gpg gpgv; do
			command -v "$_c" >/dev/null 2>&1 || _missing="$_missing $_c"
		done
		[ -z "$_missing" ] || die "missing to download and check the package:$_missing (install them, or use --deb)"
	fi
}

# repo_key: downloads the APT repository key into $TMP/relais.asc and checks
# that it carries the pinned fingerprint APT_FINGERPRINT, and only that one.
repo_key() {
	download "$APT/relais.asc" "$TMP/relais.asc" || die "APT repository key unreachable: $APT/relais.asc"
	mkdir -m 0700 "$TMP/gnupg"
	GNUPGHOME="$TMP/gnupg" gpg --batch --show-keys --with-colons "$TMP/relais.asc" >"$TMP/key.txt" 2>/dev/null ||
		die "APT repository key unreadable"
	_n=$(grep -c '^pub:' "$TMP/key.txt" || true)
	_fpr=$(awk -F: '$1 == "fpr" { print $10; exit }' "$TMP/key.txt")
	if [ "$_n" != 1 ] || [ "$_fpr" != "$APT_FINGERPRINT" ]; then
		die "unexpected APT repository key (fingerprint ${_fpr:-?}, $APT_FINGERPRINT expected): nothing installed"
	fi
	info "repository key: fingerprint $_fpr checked"
}

# index_entry <version>: puts into EXPECTED "<sha256> <size>" of the
# relais-agent-lite package of that version for $ARCH, read from the
# signed index of the APT repository (InRelease checked by the key with
# fingerprint APT_FINGERPRINT, then Packages checked by InRelease); empty
# if the package is not there.
index_entry() {
	repo_key
	GNUPGHOME="$TMP/gnupg" gpg --batch --yes --dearmor -o "$TMP/relais.gpg" "$TMP/relais.asc" 2>/dev/null ||
		die "APT repository key unreadable"
	download "$APT/dists/stable/InRelease" "$TMP/InRelease" || die "APT repository index unreachable: $APT/dists/stable/InRelease"
	# gpgv only returns the signed text: only that is read afterwards.
	gpgv --keyring "$TMP/relais.gpg" --output "$TMP/Release" "$TMP/InRelease" >"$TMP/gpgv.log" 2>&1 ||
		die "APT repository index: signature refused ($APT/dists/stable/InRelease): nothing installed"
	_index=main/binary-$ARCH/Packages
	_line=$(awk -v f="$_index" '/^SHA256:/ { s = 1; next } /^[^ ]/ { s = 0 } s && $3 == f { print $1, $2; exit }' "$TMP/Release")
	[ -n "$_line" ] || die "$_index missing from the signed index of the APT repository"
	download "$APT/dists/stable/$_index" "$TMP/Packages" || die "APT repository index unreachable: $APT/dists/stable/$_index"
	_got="$(sha256sum "$TMP/Packages" | cut -d ' ' -f 1) $(wc -c <"$TMP/Packages" | tr -d ' ')"
	[ "$_got" = "$_line" ] || die "$_index differs from the signed index: nothing installed"
	EXPECTED=$(awk -v n="$PACKAGE" -v v="$1" -v a="$ARCH" '
		/^Package:/ { p = $2 } /^Version:/ { ve = $2 } /^Architecture:/ { ar = $2 }
		/^SHA256:/ { h = $2 } /^Size:/ { t = $2 }
		/^[ \t\r]*$/ { if (p == n && ve == v && ar == a) { print h, t; exit } p = ve = ar = h = t = "" }
		END { if (p == n && ve == v && ar == a) print h, t }
	' "$TMP/Packages" | head -n 1)
}

# release_package: downloads the Release .deb and authenticates it through
# the signed index of the APT repository: SHA256SUMS, unsigned, is not read.
release_package() {
	_file=${PACKAGE}_${VERSION}_$ARCH.deb
	_base="$DEPOT/agent-$VERSION"
	index_entry "$VERSION"
	_expected=$EXPECTED
	[ -n "$_expected" ] || die "$_file missing from the signed index of the APT repository: nothing installed"
	download "$_base/$_file" "$TMP/$_file" || die "cannot download $_base/$_file"
	_got="$(sha256sum "$TMP/$_file" | cut -d ' ' -f 1) $(wc -c <"$TMP/$_file" | tr -d ' ')"
	[ "$_expected" = "$_got" ] ||
		die "$_file differs from the signed index of the APT repository (expected $_expected, got $_got): nothing installed"
	info "package checked by the signed index of the APT repository: ${_got% *}"
	DEB="$TMP/$_file"
}

# local_package: checks a .deb given with --deb.
local_package() {
	_p=$(dpkg-deb --field "$LOCAL_DEB" Package 2>/dev/null) || die "--deb: $LOCAL_DEB is not a package"
	[ "$_p" = "$PACKAGE" ] || die "--deb: package $_p, $PACKAGE expected"
	_a=$(dpkg-deb --field "$LOCAL_DEB" Architecture)
	[ "$_a" = "$ARCH" ] || die "--deb: package for $_a, $ARCH expected on this host"
	VERSION=$(dpkg-deb --field "$LOCAL_DEB" Version)
	info "local package: $LOCAL_DEB ($VERSION, no checksum to check)"
	DEB=$LOCAL_DEB
}

# apt_source: key (fingerprint checked) and deb822 source of the APT
# repository; only with --apt-source.
apt_source() {
	repo_key
	install -d -m 0755 /etc/apt/keyrings
	if install_if_changed "$TMP/relais.asc" "$APT_KEY" 0644 root:root; then
		info "key written: $APT_KEY"
	fi
	cat >"$TMP/relais.sources" <<EOF
Types: deb
URIs: $APT
Suites: stable
Components: main
Signed-By: $APT_KEY
EOF
	if install_if_changed "$TMP/relais.sources" "$APT_SOURCES" 0644 root:root; then
		info "APT source declared: $APT_SOURCES"
	fi
}

install_package() {
	step 2/5 "Package $PACKAGE"
	_before=$(package_status "$PACKAGE")
	if [ "$APT_SOURCE" = 1 ]; then
		apt_source
		_target=$PACKAGE
		[ -z "$VERSION" ] || _target="$PACKAGE=$VERSION"
		DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=600 update >"$TMP/apt.log" 2>&1 ||
			{ tail -n 15 "$TMP/apt.log" >&2; die "apt-get update failed"; }
		DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=600 install --no-install-recommends "$_target" \
			</dev/null >>"$TMP/apt.log" 2>&1 || { tail -n 15 "$TMP/apt.log" >&2; die "apt-get install $_target failed"; }
	else
		if [ -n "$LOCAL_DEB" ]; then
			local_package
		else
			if [ -z "$VERSION" ]; then
				VERSION=$(latest_version)
				[ -n "$VERSION" ] || die "latest agent-* Release not found (GitHub unreachable?): give --version X.Y.Z"
			fi
			info "version: agent-$VERSION"
		fi
		if [ "$_before" = "$VERSION install ok installed" ]; then
			info "already installed: $VERSION"
		else
			[ -n "$LOCAL_DEB" ] || release_package
			dpkg -i "$DEB" >"$TMP/dpkg.log" 2>&1 || {
				sed 's/^/      /' "$TMP/dpkg.log" >&2
				die "dpkg -i $DEB failed"
			}
		fi
	fi
	_after=$(package_status "$PACKAGE")
	if [ "$_before" = "$_after" ]; then
		info "unchanged: $("$BINARY" version)"
	else
		info "installed: $("$BINARY" version)"
	fi
	"$BINARY" version >/dev/null 2>&1 || die "the agent does not run on this host (architecture $ARCH?)"
}

write_installation() {
	step 3/5 "Settings and tools"
	printf '{\n  "mode": "lite"\n}\n' >"$TMP/installation.json"
	install -d -m 0755 "$(dirname "$INSTALLATION")"
	if install_if_changed "$TMP/installation.json" "$INSTALLATION" 0640 "root:$USER_AGENT"; then
		info "written: $INSTALLATION"
	else
		info "unchanged: $INSTALLATION"
	fi
	if [ "$NO_TOOLS" = 0 ] && [ -n "$(missing_tools)" ]; then
		install_tools
	fi
	_missing=$(missing_tools)
	if [ -z "$_missing" ]; then
		info "tools: ping, traceroute, nmap, dumpcap present"
	elif [ "$NO_TOOLS" = 1 ]; then
		info "tools missing (--no-tools, not installed):$_missing"
		info "the hub hides the tools this agent cannot run"
	else
		info "tools missing:$_missing"
		info "the hub hides the tools this agent cannot run"
	fi
}

# missing_tools: the tools the agent looks for that are not in PATH, each
# preceded by a space.
missing_tools() {
	for _c in ping traceroute nmap dumpcap; do
		command -v "$_c" >/dev/null 2>&1 || printf ' %s' "$_c"
	done
}

# install_tools: installs the packages of the missing tools with apt,
# without recommends. tshark brings dumpcap: wireshark-common is preseeded
# not to install it setuid (no capture group, no file capabilities), the
# agent captures with the CAP_NET_RAW of its unit. Offline, apt fails fast
# (no retry, bounded timeouts): a warning, never a fatal error.
install_tools() {
	_packages=
	for _c in $(missing_tools); do
		case "$_c" in
		ping) _packages="$_packages iputils-ping" ;;
		dumpcap) _packages="$_packages tshark" ;;
		*) _packages="$_packages $_c" ;;
		esac
	done
	if ! command -v apt-get >/dev/null 2>&1; then
		warn "tools not installed: apt-get missing"
		return 0
	fi
	case "$_packages" in
	*tshark*)
		echo 'wireshark-common wireshark-common/install-setuid boolean false' | debconf-set-selections ||
			{
				warn "tools not installed: debconf-set-selections failed, dumpcap could end up setuid"
				return 0
			}
		;;
	esac
	set -- -q -y -o Acquire::Retries=0 -o Acquire::http::Timeout=20 -o Acquire::https::Timeout=20 \
		-o DPkg::Lock::Timeout=120
	# An index that fails to download is only a warning of apt-get update:
	# the install below says whether the packages are reachable.
	DEBIAN_FRONTEND=noninteractive timeout 300 apt-get "$@" update </dev/null >"$TMP/tools.log" 2>&1 || true
	# shellcheck disable=SC2086 # one word per package
	if DEBIAN_FRONTEND=noninteractive apt-get "$@" install --no-install-recommends $_packages \
		</dev/null >>"$TMP/tools.log" 2>&1; then
		info "tools installed:$_packages"
		# The agent looks for its tools when it starts.
		if has_systemd; then
			systemctl try-restart "$SERVICE" || warn "$SERVICE did not restart: it sees the new tools at its next start"
		fi
	else
		warn "tools not installed (apt-get install$_packages failed):"
		grep '^E:' "$TMP/tools.log" | tail -n 3 | sed 's/^/        /' || true
	fi
}

pair() {
	step 4/5 "Pairing"
	if [ "$NO_PAIR" = 1 ]; then
		info "skipped (--no-pair)"
		return 0
	fi
	if is_paired && [ "$REPAIR" = 0 ]; then
		info "already paired; --repair to pair again"
		return 0
	fi
	if [ -z "$HUB" ] || [ -z "$CODE" ]; then
		info "not now: run again with --hub and RELAIS_PAIRING_CODE (or --code)"
		return 0
	fi
	info "hub: $HUB"
	set -- appairer --hub "$HUB" --code-stdin
	[ -z "$HOSTNAME_ANNOUNCED" ] || set -- "$@" --nom-hote "$HOSTNAME_ANNOUNCED"
	[ "$HTTP_ALLOWED" = 1 ] && set -- "$@" --insecure-http
	# The code reaches the agent on its standard input (printf is a shell
	# builtin): never as an argument, so never visible in ps.
	if ! printf '%s\n' "$CODE" | runuser -u "$USER_AGENT" -- env RELAIS_AGENT_STATE_DIR="$STATE" "$BINARY" "$@" \
		>"$TMP/pair.log" 2>&1; then
		sed 's/^/      /' "$TMP/pair.log" >&2
		die "pairing refused or hub unreachable (a code is valid 24 h, once): run again with a new code"
	fi
	sed 's/^/      /' "$TMP/pair.log"
	# A running agent waiting for a pairing picks it up by itself; one that
	# was already paired keeps its old token until restarted.
	if [ "$REPAIR" = 1 ] && has_systemd; then
		systemctl restart "$SERVICE" || warn "$SERVICE did not restart"
	fi
}

finish() {
	step 5/5 "Service"
	if has_systemd; then
		if systemctl is-active --quiet "$SERVICE"; then
			info "$SERVICE: active"
		else
			warn "$SERVICE: not active (systemctl status $SERVICE)"
		fi
		printf '\nLite agent installed. Log: journalctl -u %s -f\n' "$SERVICE"
	else
		warn "systemd missing: start it by hand (relais-agent lite, as $USER_AGENT)"
	fi
}

main() {
	read_options "$@"
	[ "$(id -u)" = 0 ] || die "run as root (sudo)"
	trap cleanup EXIT
	trap 'exit 130' INT TERM HUP
	TMP=$(mktemp -d) || die "mktemp -d failed"

	if [ "$UNINSTALL" = 1 ]; then
		uninstall
		return 0
	fi
	check_options
	check_system
	install_package
	write_installation
	pair
	finish
}

# The whole script is read before it runs: safe with curl … | sh.
main "$@"
