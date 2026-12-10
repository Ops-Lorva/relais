#!/usr/bin/env bash
# Tests the dates of the files of the two agent packages (scripts/paquet.sh,
# scripts/package-lite.sh), the condition of a reproducible build:
#   - SOURCE_DATE_EPOCH set: every file is dated from it, also from a copy
#     of the tree without history (git archive of a tag), and two builds
#     give the same bytes;
#   - SOURCE_DATE_EPOCH unset, in the repository: date of its last commit;
#   - SOURCE_DATE_EPOCH unset, a copy without history placed inside another
#     repository: never the date of that other repository, and a warning.
#
#   deploy/tests/package-dates.sh
#
# A stub stands in for the agent binary. Needs dpkg-deb, gzip and git.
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

binary=$work/relais-agent
printf '#!/bin/sh\nexit 0\n' >"$binary"
chmod 0755 "$binary"

# Copy of the tree without history, as git archive extracts it, inside an
# unrelated repository whose only commit is dated 2001-09-09.
outer=$work/outer
mkdir -p "$outer/src"
cp -R "$root/scripts" "$root/deploy" "$root/LICENSE" "$outer/src/"
git -C "$outer" init -q
GIT_AUTHOR_DATE=@1000000000 GIT_COMMITTER_DATE=@1000000000 \
	git -C "$outer" -c user.name=test -c user.email=test@example.test commit -q --allow-empty -m outer
copy=$outer/src

# dates <deb>: the distinct dates (epoch) of the files and folders it ships.
dates() {
	local x
	x=$(mktemp -d -p "$work")
	dpkg-deb --fsys-tarfile "$1" | tar -x -C "$x"
	find "$x" -mindepth 1 -exec stat -c %Y {} + | sort -u
}

epoch=1700000000
for script in paquet.sh package-lite.sh; do
	out=$work/$script
	a=$(SOURCE_DATE_EPOCH=$epoch "$copy/scripts/$script" 1.4.0 amd64 "$binary" "$out/a")
	b=$(SOURCE_DATE_EPOCH=$epoch "$copy/scripts/$script" 1.4.0 amd64 "$binary" "$out/b")
	check "$script: files dated from SOURCE_DATE_EPOCH without history" test "$(dates "$a")" = "$epoch"
	check "$script: two builds give the same bytes" cmp -s "$a" "$b"

	if prefix=$(git -C "$root" rev-parse --show-prefix 2>/dev/null) && [[ -z "$prefix" ]] &&
		last=$(git -C "$root" log -1 --format=%ct 2>/dev/null); then
		c=$(env -u SOURCE_DATE_EPOCH "$root/scripts/$script" 1.4.0 amd64 "$binary" "$out/c")
		check "$script: unset, date of the last commit" test "$(dates "$c")" = "$last"
	else
		echo "skip $script: unset, date of the last commit ($root is not the top of a git repository)"
	fi

	d=$(env -u SOURCE_DATE_EPOCH "$copy/scripts/$script" 1.4.0 amd64 "$binary" "$out/d" 2>"$out/stderr")
	check "$script: unset without history, not the date of another repository" \
		bash -c "! grep -qx 1000000000 <<<'$(dates "$d")'"
	check "$script: unset without history, warned" grep -q SOURCE_DATE_EPOCH "$out/stderr"
done

exit "$fail"
