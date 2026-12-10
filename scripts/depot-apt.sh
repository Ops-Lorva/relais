#!/bin/sh
# Adds .deb packages to the Relais APT repository and signs it.
#
#   APT_GPG_KEY="$(cat cle-privee.asc)" scripts/depot-apt.sh <repository folder> <package.deb>...
#
# The folder (apt/ of the gh-pages branch in CI) keeps the versions already
# published: the packages are added to pool/, never is a file there
# replaced or removed. The indexes of the "stable" suite, "main" component
# (amd64, arm64, armhf), are rebuilt over the whole pool/, then Release is
# signed (InRelease and Release.gpg). The public key is written to relais.asc.
#
# Environment:
#   APT_GPG_KEY             private signing key, armoured (CI secret)
#   APT_GPG_PASSPHRASE      its passphrase, if it has one
#   APT_EMPREINTE_ATTENDUE  if set, refuses a key with another fingerprint
#                           (the CI puts there the one pinned in deploy/install.sh)
#
# Requires gpg and apt-ftparchive (apt-utils package).
set -eu

SUITE=stable
COMPOSANT=main
ARCHS="amd64 arm64 armhf"

die() {
	printf 'depot-apt.sh : %s\n' "$*" >&2
	exit 1
}

[ $# -ge 2 ] || die "usage : depot-apt.sh <dossier du dépôt> <paquet.deb>..."
[ -n "${APT_GPG_KEY:-}" ] || die "APT_GPG_KEY vide : clé privée de signature attendue"
command -v apt-ftparchive >/dev/null || die "apt-ftparchive absent (paquet apt-utils)"
command -v gpg >/dev/null || die "gpg absent"
DEPOT=$1
shift

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
export GNUPGHOME="$TMP/gnupg"
mkdir -m 0700 "$GNUPGHOME"
printf '%s\n' "$APT_GPG_KEY" | gpg --batch --quiet --import 2>/dev/null || die "APT_GPG_KEY illisible"
EMPREINTE=$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" { print $10; exit }')
[ -n "$EMPREINTE" ] || die "aucune clé secrète dans APT_GPG_KEY"
if [ -n "${APT_EMPREINTE_ATTENDUE:-}" ] && [ "$EMPREINTE" != "$APT_EMPREINTE_ATTENDUE" ]; then
	die "clé d'empreinte $EMPREINTE, $APT_EMPREINTE_ATTENDUE attendue (EMPREINTE_APT de deploy/install.sh)"
fi
printf 'clé : %s\n' "$EMPREINTE"

# Packages: added to the pool. The same name already published must be
# identical; a published version never changes.
for deb in "$@"; do
	[ -f "$deb" ] || die "$deb introuvable"
	nom=$(basename "$deb")
	paquet=$(dpkg-deb --field "$deb" Package)
	case "$paquet" in
	lib*) initiale=$(printf '%s' "$paquet" | cut -c 1-4) ;;
	*) initiale=$(printf '%s' "$paquet" | cut -c 1) ;;
	esac
	pool="$DEPOT/pool/$COMPOSANT/$initiale/$paquet"
	mkdir -p "$pool"
	if [ -e "$pool/$nom" ]; then
		cmp -s "$deb" "$pool/$nom" || die "$nom déjà publié avec un autre contenu : changer de version"
		printf 'déjà publié : %s\n' "$nom"
	else
		cp "$deb" "$pool/$nom"
		printf 'ajouté : %s\n' "$nom"
	fi
done

# Indexes, rebuilt from scratch alongside then put in place.
DISTS="$DEPOT/dists/$SUITE"
for arch in $ARCHS; do
	d="$DISTS/$COMPOSANT/binary-$arch"
	mkdir -p "$d"
	(cd "$DEPOT" && apt-ftparchive --arch "$arch" packages "pool/$COMPOSANT") >"$TMP/Packages"
	gzip -9n <"$TMP/Packages" >"$TMP/Packages.gz"
	mv "$TMP/Packages" "$d/Packages"
	mv "$TMP/Packages.gz" "$d/Packages.gz"
done

# Release is computed over a copy of the indexes: the Release and the
# signatures already published do not enter into it.
mkdir -p "$TMP/suite"
cp -R "$DISTS/$COMPOSANT" "$TMP/suite/"
apt-ftparchive \
	-o APT::FTPArchive::Release::Origin=Relais \
	-o APT::FTPArchive::Release::Label=Relais \
	-o APT::FTPArchive::Release::Suite="$SUITE" \
	-o APT::FTPArchive::Release::Codename="$SUITE" \
	-o APT::FTPArchive::Release::Architectures="$ARCHS" \
	-o APT::FTPArchive::Release::Components="$COMPOSANT" \
	-o APT::FTPArchive::Release::Description="Relais (agent du boîtier)" \
	release "$TMP/suite" >"$TMP/Release"
mv "$TMP/Release" "$DISTS/Release"

# signer <gpg option> <output>
signer() {
	set -- --batch --yes --digest-algo SHA512 --local-user "$EMPREINTE" "$@"
	if [ -n "${APT_GPG_PASSPHRASE:-}" ]; then
		printf '%s\n' "$APT_GPG_PASSPHRASE" |
			gpg --pinentry-mode loopback --passphrase-fd 0 "$@"
	else
		gpg "$@" </dev/null
	fi
}
signer --clearsign --output "$TMP/InRelease" "$DISTS/Release" || die "signature de InRelease impossible"
signer --armor --detach-sign --output "$TMP/Release.gpg" "$DISTS/Release" || die "signature de Release.gpg impossible"
mv "$TMP/InRelease" "$DISTS/InRelease"
mv "$TMP/Release.gpg" "$DISTS/Release.gpg"

gpg --batch --armor --export "$EMPREINTE" >"$TMP/relais.asc"
mv "$TMP/relais.asc" "$DEPOT/relais.asc"
printf 'dépôt signé : %s (suite %s, %s)\n' "$DEPOT" "$SUITE" "$ARCHS"
