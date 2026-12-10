#!/bin/sh
# Builds the relais-agent_<version>_<arch>.deb package from an already
# compiled agent binary (make agent, or the CI).
#
#   scripts/paquet.sh <version> <arch> <binary> [output folder, default dist]
#   scripts/paquet.sh 0.3.0 arm64 bin/relais-agent-linux-arm64
#
# arch: amd64, arm64 or armhf (armv7 binary). Requires dpkg-deb and gzip.
# The deploy/relais-agent.service unit is copied as is. SOURCE_DATE_EPOCH (default: date
# of the last commit) sets the files' dates: same input, same package.
# RELAIS_MAINTAINER replaces the Maintainer field.
set -eu

die() {
	printf 'paquet.sh : %s\n' "$*" >&2
	exit 1
}

[ $# -ge 3 ] && [ $# -le 4 ] || die "usage : paquet.sh <version> <arch> <binaire> [sortie]"
VERSION=$1
ARCH=$2
BINAIRE=$3
SORTIE=${4:-dist}

case "$ARCH" in
amd64 | arm64 | armhf) ;;
*) die "architecture $ARCH non prise en charge (amd64, arm64, armhf)" ;;
esac
printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([~+][0-9A-Za-z.]+)?$' ||
	die "version $VERSION invalide (X.Y.Z attendu)"
[ -f "$BINAIRE" ] || die "binaire $BINAIRE introuvable"

RACINE=$(cd "$(dirname "$0")/.." && pwd)
DEPLOY=$RACINE/deploy
# Without SOURCE_DATE_EPOCH: date of the last commit, only if $RACINE is the
# top of its repository (a copy without history extracted inside another
# repository must not take that one's date); otherwise now, with a warning.
if [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
	if prefix=$(git -C "$RACINE" rev-parse --show-prefix 2>/dev/null) && [ -z "$prefix" ]; then
		SOURCE_DATE_EPOCH=$(git -C "$RACINE" log -1 --format=%ct 2>/dev/null || true)
	fi
	if [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
		printf 'paquet.sh : SOURCE_DATE_EPOCH unset and no git history: files dated now, package not reproducible\n' >&2
		SOURCE_DATE_EPOCH=$(date +%s)
	fi
fi
export SOURCE_DATE_EPOCH
MAINTAINER=${RELAIS_MAINTAINER:-Ops-Lorva <ops-lorva@users.noreply.github.com>}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
R=$TMP/racine

# copier <source> <destination in the package> <mode>
copier() {
	install -D -m "$3" "$1" "$R$2"
}

copier "$BINAIRE" /usr/bin/relais-agent 0755

UNITES=/usr/lib/systemd/system
grep -q '^ExecStart=/usr/bin/relais-agent' "$DEPLOY/relais-agent.service" ||
	die "deploy/relais-agent.service ne lance pas /usr/bin/relais-agent"
copier "$DEPLOY/relais-agent.service" "$UNITES/relais-agent.service" 0644
copier "$DEPLOY/systeme/relais-systeme.service" "$UNITES/relais-systeme.service" 0644
copier "$DEPLOY/systeme/relais-systeme.path" "$UNITES/relais-systeme.path" 0644
copier "$DEPLOY/systeme/relais-garde.service" "$UNITES/relais-garde.service" 0644
copier "$DEPLOY/systeme/garde.nft" /usr/lib/relais/garde.nft 0644
copier "$DEPLOY/systeme/relais-parefeu.service" "$UNITES/relais-parefeu.service" 0644
copier "$DEPLOY/systeme/relais-shell.socket" "$UNITES/relais-shell.socket" 0644
copier "$DEPLOY/systeme/relais-shell@.service" "$UNITES/relais-shell@.service" 0644
copier "$DEPLOY/systeme/relais-web.socket" "$UNITES/relais-web.socket" 0644
copier "$DEPLOY/systeme/relais-web@.service" "$UNITES/relais-web@.service" 0644
copier "$DEPLOY/systeme/relais-script@.service" "$UNITES/relais-script@.service" 0644
copier "$DEPLOY/systeme/relais-script-reseau@.service" "$UNITES/relais-script-reseau@.service" 0644
copier "$DEPLOY/systeme/relais-executions-purge.service" "$UNITES/relais-executions-purge.service" 0644
copier "$DEPLOY/systeme/relais-executions-purge.timer" "$UNITES/relais-executions-purge.timer" 0644
copier "$DEPLOY/systeme/relais-maj.path" "$UNITES/relais-maj.path" 0644
copier "$DEPLOY/systeme/relais-maj.service" "$UNITES/relais-maj.service" 0644
copier "$DEPLOY/systeme/relais-maj-confiance.path" "$UNITES/relais-maj-confiance.path" 0644
copier "$DEPLOY/systeme/relais-maj-confiance.service" "$UNITES/relais-maj-confiance.service" 0644
copier "$DEPLOY/systeme/50-relais.rules" /usr/share/polkit-1/rules.d/50-relais.rules 0644
copier "$DEPLOY/systeme/70-relais-console.rules" /usr/lib/udev/rules.d/70-relais-console.rules 0644
copier "$DEPLOY/systeme/71-relais-cle.rules" /usr/lib/udev/rules.d/71-relais-cle.rules 0644
copier "$DEPLOY/systeme/modules-relais.conf" /usr/lib/modules-load.d/relais.conf 0644
copier "$DEPLOY/systeme/sshd-relais.conf" /etc/ssh/sshd_config.d/50-relais.conf 0644
copier "$DEPLOY/systeme/sudoers-relais" /etc/sudoers.d/relais 0440
copier "$DEPLOY/systeme/52relais-unattended" /etc/apt/apt.conf.d/52relais-unattended 0644
copier "$DEPLOY/debian/lintian-overrides" /usr/share/lintian/overrides/relais-agent 0644

# Helper library of the scripts (relais.sh sourced, relais.py imported):
# the files of deploy/aide, without its tests or .gitkeep, in
# /usr/lib/relais/aide/.
for f in "$DEPLOY"/aide/*; do
	[ -f "$f" ] || continue
	copier "$f" "/usr/lib/relais/aide/$(basename "$f")" 0644
done
# Root copy of the trust keys of the agent update
# ("relais-agent maj appliquer"): root folder 0755, which the relais
# account cannot write.
install -d -m 0755 "$R/var/lib/relais-maj"
DOC=$R/usr/share/doc/relais-agent
mkdir -p "$DOC"
{
	printf 'Format: https://www.debian.org/doc/packaging-manuals/copyright-format/1.0/\n'
	printf 'Upstream-Name: relais\n'
	printf 'Source: https://github.com/Ops-Lorva/relais\n\n'
	printf 'Files: *\n'
	printf 'Copyright: %s\n' "$(sed -n 's/^Copyright (c) //p' "$RACINE/LICENSE" | head -n 1)"
	printf 'License: Expat\n'
	# Licence text, without the title or the Copyright line, indented.
	sed '1,/^Copyright/d' "$RACINE/LICENSE" | sed '1{/^$/d}' | sed 's/^$/./; s/^/ /'
} >"$DOC/copyright"
DATE=$(date -u -d "@$SOURCE_DATE_EPOCH" -R)
{
	printf 'relais-agent (%s) stable; urgency=medium\n\n' "$VERSION"
	printf '  * Version %s de l'\''agent : voir la Release agent-%s.\n\n' "$VERSION" "$VERSION"
	printf ' -- %s  %s\n' "$MAINTAINER" "$DATE"
} | gzip -9n >"$DOC/changelog.gz"
chmod 0644 "$DOC/copyright" "$DOC/changelog.gz"

mkdir -p "$R/DEBIAN"
TAILLE=$(du -sk --apparent-size "$R" | cut -f 1)
sed -e "s/@VERSION@/$VERSION/" -e "s/@ARCH@/$ARCH/" -e "s/@TAILLE@/$TAILLE/" \
	-e "s|@MAINTAINER@|$MAINTAINER|" "$DEPLOY/debian/control.in" >"$R/DEBIAN/control"
for f in postinst prerm postrm; do
	install -m 0755 "$DEPLOY/debian/$f" "$R/DEBIAN/$f"
done
install -m 0644 "$DEPLOY/debian/conffiles" "$R/DEBIAN/conffiles"

# Files and folders dated from the last commit, permissions normalised.
find "$R" -type d -exec chmod 0755 {} +
find "$R" -exec touch -h -d "@$SOURCE_DATE_EPOCH" {} +

mkdir -p "$SORTIE"
DEB=$SORTIE/relais-agent_${VERSION}_${ARCH}.deb
dpkg-deb --root-owner-group -Zxz --build "$R" "$DEB" >/dev/null
printf '%s\n' "$DEB"
