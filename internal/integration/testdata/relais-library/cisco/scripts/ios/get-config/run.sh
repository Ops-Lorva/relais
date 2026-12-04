#!/bin/sh
# Get the configuration (Cisco IOS / IOS-XE): running-config, startup-config
# and show version, sent to the hub as files (relais_deposer). Read-only.
set -eu
LC_ALL=C
export LC_ALL
exec 3>&1
. "${RELAIS_AIDE:?RELAIS_AIDE missing: helper library not found}"

current=1
ok() { echo "@etape $1 ok ${2:-}" >&3; current=$(($1 + 1)); }
fail() { echo "@etape $current ko $*" >&3; echo "$*" >&2; exit 1; }

# cmd LINE [TIMEOUT] [DISPLAY] : sends a command, returns the output up to
# the prompt, without the echo of the command (its first line). With DISPLAY
# (the line holds a secret, masked), the line goes through
# relais_envoyer_secret and only DISPLAY appears in the messages.
cmd() {
	if [ -n "${3:-}" ]; then
		relais_envoyer_secret "$1"
	else
		relais_envoyer "$1"
	fi
	_r=$(relais_attendre_invite '[>#] *$' "${2:-60}") || fail "no answer from the device to « ${3:-$1} »"
	printf '%s\n' "$_r" | sed 1d
}

# capture COMMAND FILE : writes the output of COMMAND to FILE, without the
# prompt (last line) nor the « Building configuration... » banner; fails if
# the device refuses the command.
capture() {
	_c=$(cmd "$1" 180)
	printf '%s\n' "$_c" | sed -e '$d' -e '/^Building configuration\.\.\./d' >"$2"
	if grep -q -e '^% Invalid input' -e '^% Incomplete command' -e '^% Ambiguous command' "$2"; then
		fail "$1 refused by the device (privileged mode needed: check the enable secret of the credential)"
	fi
}

# 1. Device
relais_connect acces || fail "cannot connect to the device ($RELAIS_CONNEXION)"
cmd "terminal length 0" >/dev/null
ok 1

# 2. running-config (the files are written in the run folder)
date=$(date +%Y%m%d-%H%M)
capture "show running-config" running.tmp
grep -q '^end$' running.tmp || fail "running-config incomplete (no « end » line)"
hote=$(awk '$1 == "hostname" {print $2; exit}' running.tmp | tr -cd 'A-Za-z0-9._-')
hote=${hote:-device}
mv running.tmp "$hote-$date-running.cfg"
ok 2 "$hote, $(wc -l <"$hote-$date-running.cfg" | tr -d ' ') lines"

# 3. startup-config (may not exist on a new device)
capture "show startup-config" startup.tmp
if grep -q -e 'not present' -e 'No such file' startup.tmp; then
	startup=
	ok 3 "no startup-config on the device"
else
	startup=$hote-$date-startup.cfg
	mv startup.tmp "$startup"
	ok 3 "$(wc -l <"$startup" | tr -d ' ') lines"
fi

# 4. show version
capture "show version" "$hote-$date-version.txt"
version=$(grep -m1 'Version' "$hote-$date-version.txt" | sed -n 's/.*Version \([^ ,]*\).*/\1/p')
ok 4 "${version:-version not found}"

# 5. To the hub
for f in "$hote-$date-running.cfg" $startup "$hote-$date-version.txt"; do
	relais_deposer "$f" || fail "cannot send $f to the hub"
	echo "Sent: $f"
done
ok 5 "$hote-$date-*"
