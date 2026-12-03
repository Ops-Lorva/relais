#!/bin/sh
# Ajoute des paquets .deb au dépôt APT de Relais et le signe.
#
#   APT_GPG_KEY="$(cat cle-privee.asc)" scripts/depot-apt.sh <dossier du dépôt> <paquet.deb>...
#
# Le dossier (apt/ de la branche gh-pages en CI) garde les versions déjà
# publiées : les paquets s'ajoutent dans pool/, jamais un fichier n'y est
# remplacé ni retiré. Les index de la suite « stable », composant « main »
# (amd64, arm64, armhf), sont refaits sur tout pool/, puis Release est signé
# (InRelease et Release.gpg). La clé publique est écrite dans relais.asc.
#
# Environnement :
#   APT_GPG_KEY             clé privée de signature, armurée (secret CI)
#   APT_GPG_PASSPHRASE      sa phrase de passe, si elle en a une
#   APT_EMPREINTE_ATTENDUE  si posée, refuse une clé d'une autre empreinte
#                           (la CI y met celle figée dans deploy/install.sh)
#
# Demande gpg et apt-ftparchive (paquet apt-utils).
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

# Paquets : ajoutés au pool. Un même nom déjà publié doit être identique ;
# une version publiée ne change jamais.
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

# Index, refaits à neuf à côté puis mis en place.
DISTS="$DEPOT/dists/$SUITE"
for arch in $ARCHS; do
	d="$DISTS/$COMPOSANT/binary-$arch"
	mkdir -p "$d"
	(cd "$DEPOT" && apt-ftparchive --arch "$arch" packages "pool/$COMPOSANT") >"$TMP/Packages"
	gzip -9n <"$TMP/Packages" >"$TMP/Packages.gz"
	mv "$TMP/Packages" "$d/Packages"
	mv "$TMP/Packages.gz" "$d/Packages.gz"
done

# Release est calculé sur une copie des index : le Release et les
# signatures déjà publiés n'y entrent pas.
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

# signer <option gpg> <sortie>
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
