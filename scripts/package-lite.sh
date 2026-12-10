#!/bin/sh
# Builds the relais-agent-lite_<version>_<arch>.deb package (agent for a
# shared host, docs/en/lite-install.md) from an already compiled agent
# binary (make agent, or the CI).
#
#   scripts/package-lite.sh <version> <arch> <binary> [output folder, default dist]
#   scripts/package-lite.sh 1.4.0 amd64 bin/relais-agent-linux-amd64
#
# arch: amd64 or arm64. Requires dpkg-deb. The package holds the binary,
# the three units of deploy/lite and its maintainer scripts, nothing else
# (deploy/tests/package-lite.sh checks it). SOURCE_DATE_EPOCH (default:
# date of the last commit) sets the files' dates: same input, same
# package. RELAIS_MAINTAINER replaces the Maintainer field.
set -eu

die() {
	printf 'package-lite.sh: %s\n' "$*" >&2
	exit 1
}

[ $# -ge 3 ] && [ $# -le 4 ] || die "usage: package-lite.sh <version> <arch> <binary> [output]"
VERSION=$1
ARCH=$2
BINARY=$3
OUTPUT=${4:-dist}

case "$ARCH" in
amd64 | arm64) ;;
*) die "architecture $ARCH not supported (amd64, arm64)" ;;
esac
printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([~+][0-9A-Za-z.]+)?$' ||
	die "invalid version $VERSION (X.Y.Z expected)"
[ -f "$BINARY" ] || die "binary $BINARY not found"

ROOT=$(cd "$(dirname "$0")/.." && pwd)
LITE=$ROOT/deploy/lite
# Without SOURCE_DATE_EPOCH: date of the last commit, only if $ROOT is the
# top of its repository (a copy without history extracted inside another
# repository must not take that one's date); otherwise now, with a warning.
if [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
	if prefix=$(git -C "$ROOT" rev-parse --show-prefix 2>/dev/null) && [ -z "$prefix" ]; then
		SOURCE_DATE_EPOCH=$(git -C "$ROOT" log -1 --format=%ct 2>/dev/null || true)
	fi
	if [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
		printf 'package-lite.sh: SOURCE_DATE_EPOCH unset and no git history: files dated now, package not reproducible\n' >&2
		SOURCE_DATE_EPOCH=$(date +%s)
	fi
fi
export SOURCE_DATE_EPOCH
MAINTAINER=${RELAIS_MAINTAINER:-Ops-Lorva <ops-lorva@users.noreply.github.com>}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
R=$TMP/root

# put <source> <destination in the package> <mode>
put() {
	install -D -m "$3" "$1" "$R$2"
}

put "$BINARY" /usr/bin/relais-agent 0755
UNITS=/usr/lib/systemd/system
grep -qx 'ExecStart=/usr/bin/relais-agent lite' "$LITE/relais-agent-lite.service" ||
	die "deploy/lite/relais-agent-lite.service does not run relais-agent lite"
put "$LITE/relais-agent-lite.service" "$UNITS/relais-agent-lite.service" 0644
put "$LITE/relais-shell.socket" "$UNITS/relais-shell.socket" 0644
put "$LITE/relais-shell@.service" "$UNITS/relais-shell@.service" 0644

mkdir -p "$R/DEBIAN"
SIZE=$(du -sk --apparent-size "$R" | cut -f 1)
sed -e "s/@VERSION@/$VERSION/" -e "s/@ARCH@/$ARCH/" -e "s/@SIZE@/$SIZE/" \
	-e "s|@MAINTAINER@|$MAINTAINER|" "$LITE/control.in" >"$R/DEBIAN/control"
for f in postinst prerm postrm; do
	install -m 0755 "$LITE/$f" "$R/DEBIAN/$f"
done

# Files and folders dated from the last commit, permissions normalised.
find "$R" -type d -exec chmod 0755 {} +
find "$R" -exec touch -h -d "@$SOURCE_DATE_EPOCH" {} +

mkdir -p "$OUTPUT"
DEB=$OUTPUT/relais-agent-lite_${VERSION}_${ARCH}.deb
dpkg-deb --root-owner-group -Zxz --build "$R" "$DEB" >/dev/null
printf '%s\n' "$DEB"
