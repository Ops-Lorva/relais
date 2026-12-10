#!/bin/sh
# Installs or upgrades a Relais box (Debian 13 / Raspberry Pi OS 13,
# arm64, armhf or amd64) from the relais-agent package. Run as root:
#
#   curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/agent-1.5.1/deploy/install.sh \
#     | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
#
# It adds the signed Relais APT repository (key fingerprint pinned below),
# installs the package and its dependencies, writes the pre-enrolment settings
# (/etc/relais/installation.json), draws the local secrets, the certificate and
# the label, then offers pairing.
#
# Run again, it upgrades the package and changes nothing else: secrets kept,
# settings kept (unless options say otherwise), no re-pairing (unless
# --reappairer). It never deletes /var/lib/relais. Secrets are only
# displayed once, when drawn; the pairing code never.
# To keep it out of ps as well, pass it through
# RELAIS_PAIRING_CODE rather than --code:
#
#   RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
#     sh install.sh --hub https://relais.example.com
#
# Testing: RELAIS_INSTALL_APT overrides the APT repository URL,
# RELAIS_INSTALL_DEPOT the Releases one, RELAIS_INSTALL_RELEASES the one of the
# Releases list (GitHub API).
set -eu

DEPOT_GITHUB=Ops-Lorva/relais
DEPOT="${RELAIS_INSTALL_DEPOT:-https://github.com/$DEPOT_GITHUB/releases/download}"
RELEASES="${RELAIS_INSTALL_RELEASES:-https://api.github.com/repos/$DEPOT_GITHUB/releases?per_page=100}"
APT="${RELAIS_INSTALL_APT:-https://ops-lorva.github.io/relais/apt}"
# Fingerprint of the APT repository signing key (deploy/apt/relais.asc). It
# also authenticates a package taken from a Release (--source release).
EMPREINTE_APT=C1E6F249803D71AE53EF48984CD4905480CADF3A
CLE_APT=/etc/apt/keyrings/relais.asc
SOURCES_APT=/etc/apt/sources.list.d/relais.sources
BINAIRE=/usr/bin/relais-agent
ETAT=/var/lib/relais
INSTALLATION=/etc/relais/installation.json
ETIQUETTE=/root/relais-etiquette.pdf
UTILISATEUR=relais
GROUPE_TECH=relais-tech
# Passwords: no ambiguous characters (0/O, 1/l/I).
ALPHABET=ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789
FUSEAUX="Europe/Paris Europe/Brussels Europe/Zurich Europe/Luxembourg America/Toronto UTC"

usage() {
	cat <<'FIN'
Usage : install.sh [options]

Paquet
  --deb <fichier>              installe ce paquet local (hors ligne, essais)
  --source apt|release         dépôt APT (défaut) ou paquet de la Release GitHub,
                               authentifié par l'index signé du dépôt APT
  --version <X.Y.Z>            version de l'agent (défaut : la dernière agent-*)

Boîtier (première installation : questions si un terminal est là)
  --nom-hote <nom>             nom d'hôte du boîtier, annoncé au hub
  --fuseau <Zone/Ville>        fuseau horaire (défaut : celui du système)
  --ssh-mot-de-passe oui|non   SSH par mot de passe (défaut : non)
  --web-reseau-client technicien|non
                               page web locale depuis le réseau client
                               (défaut : technicien)
  --technicien <compte>        ajoute ce compte du boîtier au groupe relais-tech :
                               « sudo -u relais relais-agent technicien » en SSH

Appairage
  --hub <url>                  URL du hub (https://relais.example.com)
  --code <code>                code d'appairage (Boîtiers → Ajouter dans le hub) ;
                               défaut : variable d'environnement RELAIS_PAIRING_CODE
  --sans-appairage             n'appaire pas (à faire plus tard)
  --reappairer                 appaire même si le boîtier l'est déjà
  --insecure-http              accepte un hub en http:// (banc d'essai : code et
                               jeton passent en clair) ; ou RELAIS_INSECURE_HTTP=1

Divers
  --non-interactif             aucune question : options, sinon valeurs gardées
                               ou par défaut
  --sans-systemd               ne touche pas aux services (conteneur, chroot)
  --desinstaller               retire le paquet ; garde /var/lib/relais,
                               /etc/relais et les comptes
  -h, --help                   cette aide
FIN
}

etape() { printf '\n[%s] %s\n' "$1" "$2"; }
info() { printf '      %s\n' "$*"; }
avert() { printf '      attention : %s\n' "$*"; }
die() {
	printf '\nÉCHEC : %s\n' "$*" >&2
	exit 1
}

# --- options -------------------------------------------------------------

HUB=
CODE=${RELAIS_PAIRING_CODE:-}
NOM_HOTE=
VERSION=
DEB_LOCAL=
SOURCE=
FUSEAU=
SSH_MDP=
WEB_CLIENT=
TECHNICIEN=
SANS_APPAIRAGE=0
REAPPAIRER=0
HTTP_AUTORISE=0
[ "${RELAIS_INSECURE_HTTP:-}" = 1 ] && HTTP_AUTORISE=1
SANS_SYSTEMD=0
DESINSTALLER=0
NON_INTERACTIF=0

valeur() {
	[ $# -ge 2 ] && [ -n "$2" ] || die "$1 attend une valeur"
}

lire_options() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--hub) valeur "$@"; HUB=$2; shift ;;
		--hub=*) HUB=${1#*=} ;;
		--code) valeur "$@"; CODE=$2; shift ;;
		--code=*) CODE=${1#*=} ;;
		--nom-hote) valeur "$@"; NOM_HOTE=$2; shift ;;
		--nom-hote=*) NOM_HOTE=${1#*=} ;;
		--version) valeur "$@"; VERSION=$2; shift ;;
		--version=*) VERSION=${1#*=} ;;
		--deb) valeur "$@"; DEB_LOCAL=$2; shift ;;
		--deb=*) DEB_LOCAL=${1#*=} ;;
		--source) valeur "$@"; SOURCE=$2; shift ;;
		--source=*) SOURCE=${1#*=} ;;
		--fuseau) valeur "$@"; FUSEAU=$2; shift ;;
		--fuseau=*) FUSEAU=${1#*=} ;;
		--ssh-mot-de-passe) valeur "$@"; SSH_MDP=$2; shift ;;
		--ssh-mot-de-passe=*) SSH_MDP=${1#*=} ;;
		--web-reseau-client) valeur "$@"; WEB_CLIENT=$2; shift ;;
		--web-reseau-client=*) WEB_CLIENT=${1#*=} ;;
		--technicien) valeur "$@"; TECHNICIEN=$2; shift ;;
		--technicien=*) TECHNICIEN=${1#*=} ;;
		--sans-appairage) SANS_APPAIRAGE=1 ;;
		--reappairer) REAPPAIRER=1 ;;
		--insecure-http) HTTP_AUTORISE=1 ;;
		--non-interactif) NON_INTERACTIF=1 ;;
		--sans-systemd) SANS_SYSTEMD=1 ;;
		--desinstaller) DESINSTALLER=1 ;;
		--binaire | --binaire=*) die "--binaire n'existe plus : installer le paquet avec --deb <fichier>" ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "option inconnue : $1" ;;
		esac
		shift
	done
	VERSION=${VERSION#agent-}
	VERSION=${VERSION#v}
}

# correspond <value> <extended regex>: the whole value matches.
correspond() {
	printf '%s\n' "$1" | grep -Eqx -- "$2"
}

valider_nom_hote() {
	correspond "$1" '[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?' ||
		die "nom d'hôte invalide : $1 (minuscules, chiffres et tirets, 63 caractères au plus)"
}

valider_fuseau() {
	correspond "$1" '[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}' || die "fuseau invalide : $1"
	if [ -d /usr/share/zoneinfo ] && [ ! -f "/usr/share/zoneinfo/$1" ]; then
		die "fuseau inconnu : $1 (voir /usr/share/zoneinfo)"
	fi
}

# valider_hub <url>: https://, or http:// with --insecure-http.
valider_hub() {
	case "$1" in
	https://*) ;;
	http://*)
		[ "$HTTP_AUTORISE" = 1 ] ||
			die "hub en http:// refusé : https:// attendu ($1) ; --insecure-http pour un banc d'essai, le code et le jeton passeraient en clair"
		;;
	*) die "l'URL du hub doit commencer par https:// : $1" ;;
	esac
}

valider_options() {
	[ -z "$VERSION" ] || correspond "$VERSION" '[0-9]+\.[0-9]+\.[0-9]+' || die "--version : X.Y.Z attendu ($VERSION)"
	case "$SOURCE" in
	"" | apt | release) ;;
	*) die "--source : apt ou release ($SOURCE)" ;;
	esac
	[ -z "$NOM_HOTE" ] || valider_nom_hote "$NOM_HOTE"
	[ -z "$FUSEAU" ] || valider_fuseau "$FUSEAU"
	case "$SSH_MDP" in
	"" | oui | non) ;;
	*) die "--ssh-mot-de-passe : oui ou non ($SSH_MDP)" ;;
	esac
	case "$WEB_CLIENT" in
	"" | technicien | non) ;;
	*) die "--web-reseau-client : technicien ou non ($WEB_CLIENT)" ;;
	esac
	[ -z "$HUB" ] || valider_hub "$HUB"
	if [ -n "$DEB_LOCAL" ]; then
		[ -f "$DEB_LOCAL" ] || die "--deb : $DEB_LOCAL introuvable"
	fi
	if [ -n "$TECHNICIEN" ]; then
		getent passwd "$TECHNICIEN" >/dev/null || die "--technicien : compte $TECHNICIEN inconnu sur ce boîtier"
	fi
}

# --- utilities -----------------------------------------------------------

TMP=
STTY_A_RETABLIR=0
nettoyer() {
	if [ "$STTY_A_RETABLIR" = 1 ]; then
		stty echo </dev/tty 2>/dev/null || true
	fi
	if [ -n "$TMP" ]; then
		rm -rf "$TMP"
	fi
}

# In a subshell: under dash, a failed redirection on « : » would
# exit the script.
a_un_terminal() {
	(: </dev/tty) 2>/dev/null
}

interactif() {
	[ "$NON_INTERACTIF" = 0 ] && a_un_terminal
}

# demander <variable> <prompt> [secret]: reads a value from the terminal.
demander() {
	printf '%s' "$2" >/dev/tty
	if [ "${3:-}" = secret ]; then
		STTY_A_RETABLIR=1
		stty -echo </dev/tty
	fi
	IFS= read -r _reponse </dev/tty || _reponse=
	if [ "${3:-}" = secret ]; then
		stty echo </dev/tty
		STTY_A_RETABLIR=0
		printf '\n' >/dev/tty
	fi
	eval "$1=\$_reponse"
	unset _reponse
}

a_systemd() {
	[ "$SANS_SYSTEMD" = 0 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]
}

est_appaire() {
	[ -s "$ETAT/agent.json" ]
}

# champ_json <file> <field>: reads a simple field (one key per line).
champ_json() {
	sed -n "s/^[[:space:]]*\"$2\":[[:space:]]*\"\{0,1\}\([^\",]*\)\"\{0,1\},\{0,1\}[[:space:]]*\$/\1/p" "$1" 2>/dev/null | head -n 1
}

decrire_boitier() {
	_id=$(champ_json "$ETAT/agent.json" boitier_id)
	_nom=$(champ_json "$ETAT/agent.json" nom)
	printf 'boîtier %s (%s)' "${_id:-?}" "${_nom:-sans nom}"
}

# tirer <length> [alphabet]: random string (/dev/urandom).
tirer() {
	LC_ALL=C tr -dc "${2:-$ALPHABET}" </dev/urandom | head -c "$1"
}

telecharger() {
	curl -fsSL --retry 3 --connect-timeout 15 -o "$2" "$1"
}

# installer_si_change <source> <target> <mode> [owner:group]: installs the
# file if it differs; returns 0 if it was installed.
installer_si_change() {
	if [ -e "$2" ] && cmp -s "$1" "$2"; then
		return 1
	fi
	install -m "$3" -o "${4%%:*}" -g "${4##*:}" "$1" "$2"
}

# apt_journal: unattended-upgrades (installed by the package) may hold the
# dpkg lock; apt-get waits for it instead of failing. Its first run takes more
# than 20 min on a Pi 3: up to 1 h.
apt_journal() {
	DEBIAN_FRONTEND=noninteractive apt-get -q -y -o DPkg::Lock::Timeout=3600 \
		-o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold "$@" \
		</dev/null >>"$TMP/apt.log" 2>&1
}

echec_apt() {
	tail -n 15 "$TMP/apt.log" >&2
	die "$1"
}

etat_paquet() {
	dpkg-query -W -f='${Version} ${Status}' relais-agent 2>/dev/null || true
}

# derniere_version: latest published agent-X.Y.Z Release (not the hub-* ones).
derniere_version() {
	_v=
	if curl -fsSL --connect-timeout 15 -H 'Accept: application/vnd.github+json' \
		-o "$TMP/releases.json" "$RELEASES" 2>/dev/null; then
		_v=$(tr ',{}' '[\n*]' <"$TMP/releases.json" |
			sed -n 's/^[[:space:]]*"tag_name":[[:space:]]*"agent-\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)"[[:space:]]*$/\1/p' |
			sort -V | tail -n 1)
	fi
	if [ -z "$_v" ]; then
		# API unavailable (quota): « latest » only counts if it points to an agent-*.
		_url=$(curl -fsSI -o /dev/null -w '%{redirect_url}' --connect-timeout 15 \
			"https://github.com/$DEPOT_GITHUB/releases/latest" 2>/dev/null || true)
		case "$_url" in
		*/tag/agent-*) _v=${_url##*/tag/agent-} ;;
		esac
	fi
	printf '%s' "$_v"
}

# --- uninstall -----------------------------------------------------------

desinstaller() {
	etape 1/1 "Paquet relais-agent"
	case "$(etat_paquet)" in
	*" installed")
		apt_journal remove relais-agent || echec_apt "apt-get remove relais-agent a échoué"
		info "paquet retiré"
		;;
	*) info "paquet déjà retiré" ;;
	esac
	if [ -e /usr/local/bin/relais-agent ] || [ -e /etc/systemd/system/relais-agent.service ]; then
		avert "installation manuelle trouvée (/usr/local/bin/relais-agent) : relancer install.sh pour la reprendre par le paquet"
	fi
	printf '\nAgent désinstallé. Conservés : %s (identité et appairage du boîtier), %s,\n' "$ETAT" "$INSTALLATION"
	printf '/srv/relais et les comptes %s et tech. Une réinstallation reprend le même appairage.\n' "$UTILISATEUR"
	if [ -e "$SOURCES_APT" ]; then
		printf 'Dépôt APT toujours déclaré : %s\n' "$SOURCES_APT"
	fi
}

# --- installation --------------------------------------------------------

# champ_os <variable>: reads a variable from /etc/os-release.
champ_os() {
	(
		# shellcheck disable=SC1091
		. /etc/os-release
		eval "printf '%s' \"\${$1:-}\""
	)
}

verifier_systeme() {
	etape 1/8 "Système"
	[ -r /etc/os-release ] || die "/etc/os-release absent : système non reconnu"
	_id=$(champ_os ID)
	_like=$(champ_os ID_LIKE)
	_ver=$(champ_os VERSION_ID)
	_nom=$(champ_os PRETTY_NAME)
	_nom=${_nom:-$_id}
	case " $_id $_like " in
	*" debian "*) ;;
	*) die "système $_nom non pris en charge : Debian 13 (ou dérivée) attendue" ;;
	esac
	if [ "$_ver" != 13 ]; then
		avert "$_nom : seule Debian 13 est testée"
	fi
	info "système : $_nom"

	_arch=$(dpkg --print-architecture 2>/dev/null || uname -m)
	case "$_arch" in
	amd64 | x86_64) ARCH=amd64 ;;
	arm64 | aarch64) ARCH=arm64 ;;
	armhf | armv7l | armv8l) ARCH=armhf ;;
	*) die "architecture $_arch non prise en charge (amd64, arm64, armhf)" ;;
	esac
	info "architecture : $ARCH"

	command -v runuser >/dev/null 2>&1 || die "runuser absent (paquet util-linux)"
	if a_systemd; then
		info "systemd : présent"
	else
		avert "systemd absent : services ni démarrés ni redémarrés"
	fi

	if [ -n "$DEB_LOCAL" ]; then
		SOURCE=deb
	elif [ -z "$SOURCE" ]; then
		SOURCE=apt
	fi
	if [ "$SOURCE" != deb ] && [ -z "$EMPREINTE_APT" ]; then
		die "empreinte du dépôt APT absente : --deb <fichier>"
	fi
}

installer_outils() {
	etape 2/8 "Outils de l'installation"
	_outils="ca-certificates curl"
	case "$SOURCE" in
	apt) _outils="$_outils gpg" ;;
	release) _outils="$_outils gpg gpgv" ;;
	esac
	_manque=
	for _p in $_outils; do
		dpkg-query -W -f='${Status}' "$_p" 2>/dev/null | grep -q 'install ok installed' || _manque="$_manque $_p"
	done
	if [ -z "$_manque" ]; then
		info "déjà présents : $_outils"
		return 0
	fi
	info "installation de :$_manque"
	apt_journal update || echec_apt "apt-get update a échoué"
	# shellcheck disable=SC2086 # package list intended
	apt_journal install --no-install-recommends $_manque || echec_apt "apt-get n'a pas pu installer$_manque"
}

# cle_depot: downloads the APT repository key into $TMP/relais.asc and checks
# that it carries the pinned fingerprint EMPREINTE_APT, and only that one.
cle_depot() {
	telecharger "$APT/relais.asc" "$TMP/relais.asc" || die "clé du dépôt APT injoignable : $APT/relais.asc"
	mkdir -m 0700 "$TMP/gnupg"
	GNUPGHOME="$TMP/gnupg" gpg --batch --show-keys --with-colons "$TMP/relais.asc" >"$TMP/cle.txt" 2>/dev/null ||
		die "clé du dépôt APT illisible"
	_nb=$(grep -c '^pub:' "$TMP/cle.txt" || true)
	_fpr=$(awk -F: '$1 == "fpr" { print $10; exit }' "$TMP/cle.txt")
	if [ "$_nb" != 1 ] || [ "$_fpr" != "$EMPREINTE_APT" ]; then
		die "clé du dépôt APT inattendue (empreinte ${_fpr:-?}, $EMPREINTE_APT attendue) : rien n'est installé"
	fi
	info "clé du dépôt : empreinte $_fpr vérifiée"
}

# configurer_depot: key (fingerprint checked) and deb822 source of the APT repository.
configurer_depot() {
	cle_depot
	install -d -m 0755 /etc/apt/keyrings
	if installer_si_change "$TMP/relais.asc" "$CLE_APT" 0644 root:root; then
		info "clé posée : $CLE_APT"
	fi
	cat >"$TMP/relais.sources" <<FIN
Types: deb
URIs: $APT
Suites: stable
Components: main
Signed-By: $CLE_APT
FIN
	if installer_si_change "$TMP/relais.sources" "$SOURCES_APT" 0644 root:root; then
		info "dépôt déclaré : $SOURCES_APT"
	fi
}

# empreinte_index <version>: puts into ATTENDU « <sha256> <size> » of the
# relais-agent package of that version for $ARCH, read from the signed index of
# the APT repository (InRelease checked by the key with fingerprint EMPREINTE_APT,
# then Packages checked by InRelease); empty if the package is not there.
empreinte_index() {
	cle_depot
	GNUPGHOME="$TMP/gnupg" gpg --batch --yes --dearmor -o "$TMP/relais.gpg" "$TMP/relais.asc" 2>/dev/null ||
		die "clé du dépôt APT illisible"
	telecharger "$APT/dists/stable/InRelease" "$TMP/InRelease" || die "index du dépôt APT injoignable : $APT/dists/stable/InRelease"
	# gpgv only returns the signed text: only that is read afterwards.
	gpgv --keyring "$TMP/relais.gpg" --output "$TMP/Release" "$TMP/InRelease" >"$TMP/gpgv.log" 2>&1 ||
		die "index du dépôt APT : signature refusée ($APT/dists/stable/InRelease) : rien n'est installé"
	_index=main/binary-$ARCH/Packages
	_ligne=$(awk -v f="$_index" '/^SHA256:/ { s = 1; next } /^[^ ]/ { s = 0 } s && $3 == f { print $1, $2; exit }' "$TMP/Release")
	[ -n "$_ligne" ] || die "$_index absent de l'index signé du dépôt APT"
	telecharger "$APT/dists/stable/$_index" "$TMP/Packages" || die "index du dépôt APT injoignable : $APT/dists/stable/$_index"
	_obtenu="$(sha256sum "$TMP/Packages" | cut -d ' ' -f 1) $(wc -c <"$TMP/Packages" | tr -d ' ')"
	[ "$_obtenu" = "$_ligne" ] || die "$_index différent de l'index signé : rien n'est installé"
	ATTENDU=$(awk -v v="$1" -v a="$ARCH" '
		/^Package:/ { p = $2 } /^Version:/ { ve = $2 } /^Architecture:/ { ar = $2 }
		/^SHA256:/ { h = $2 } /^Size:/ { t = $2 }
		/^[ \t\r]*$/ { if (p == "relais-agent" && ve == v && ar == a) { print h, t; exit } p = ve = ar = h = t = "" }
		END { if (p == "relais-agent" && ve == v && ar == a) print h, t }
	' "$TMP/Packages" | head -n 1)
}

# paquet_release: downloads the Release .deb and authenticates it through
# the signed index of the APT repository (empreinte_index): SHA256SUMS,
# unsigned, is not read.
paquet_release() {
	if [ -z "$VERSION" ]; then
		VERSION=$(derniere_version)
		[ -n "$VERSION" ] || die "dernière Release agent-* introuvable (GitHub injoignable ?) : préciser --version X.Y.Z"
	fi
	_fichier=relais-agent_${VERSION}_$ARCH.deb
	_base="$DEPOT/agent-$VERSION"
	info "version : agent-$VERSION"
	empreinte_index "$VERSION"
	_attendu=$ATTENDU
	[ -n "$_attendu" ] || die "$_fichier absent de l'index signé du dépôt APT : rien n'est installé"
	telecharger "$_base/$_fichier" "$TMP/$_fichier" || die "téléchargement de $_base/$_fichier impossible"
	_obtenu="$(sha256sum "$TMP/$_fichier" | cut -d ' ' -f 1) $(wc -c <"$TMP/$_fichier" | tr -d ' ')"
	[ "$_attendu" = "$_obtenu" ] ||
		die "$_fichier différent de l'index signé du dépôt APT (attendu $_attendu, obtenu $_obtenu) : rien n'est installé"
	info "paquet vérifié par l'index signé du dépôt APT : ${_obtenu% *}"
	CIBLE="$TMP/$_fichier"
}

# paquet_local: checks a .deb given with --deb.
paquet_local() {
	_paquet=$(dpkg-deb --field "$DEB_LOCAL" Package 2>/dev/null) || die "--deb : $DEB_LOCAL n'est pas un paquet"
	[ "$_paquet" = relais-agent ] || die "--deb : paquet $_paquet, relais-agent attendu"
	_arch=$(dpkg-deb --field "$DEB_LOCAL" Architecture)
	[ "$_arch" = "$ARCH" ] || die "--deb : paquet $_arch, $ARCH attendu sur ce boîtier"
	info "paquet local : $DEB_LOCAL ($(dpkg-deb --field "$DEB_LOCAL" Version), pas de somme à vérifier)"
	cp "$DEB_LOCAL" "$TMP/relais-agent.deb"
	CIBLE="$TMP/relais-agent.deb"
}

installer_paquet() {
	etape 3/8 "Paquet relais-agent"
	_avant=$(etat_paquet)
	set --
	case "$SOURCE" in
	deb) paquet_local ;;
	release) paquet_release ;;
	apt)
		configurer_depot
		CIBLE=relais-agent
		if [ -n "$VERSION" ]; then
			CIBLE="relais-agent=$VERSION"
			set -- --allow-downgrades
		fi
		;;
	esac
	if [ "$SOURCE" = apt ]; then
		apt_journal update || echec_apt "apt-get update a échoué (dépôt injoignable ou signature refusée)"
	elif ! apt_journal update; then
		# The package is already there: only its dependencies come from the lists.
		avert "apt-get update en échec : listes des paquets peut-être anciennes"
	fi
	info "installation (attend la fin des mises à jour de sécurité en cours, s'il y en a)"
	apt_journal install "$@" "$CIBLE" || echec_apt "installation de relais-agent impossible"
	_apres=$(etat_paquet)
	if [ "$_avant" = "$_apres" ]; then
		info "déjà à jour : $("$BINAIRE" version)"
	else
		info "installé : $("$BINAIRE" version)"
	fi
	"$BINAIRE" version >/dev/null 2>&1 || die "l'agent ne se lance pas sur ce boîtier (architecture $ARCH ?)"
	installer_timesyncd
	installer_dnsmasq
	installer_ecran_web
	charger_wireguard
}

# installer_dnsmasq: the management Wi-Fi is a NetworkManager shared
# access point, which starts dnsmasq to give clients an address
# (Recommends of the package, not Depends: an upgrade by the hub goes
# through dpkg -i, which installs no dependency). Without it, the access
# point does not come up or hands out nothing.
installer_dnsmasq() {
	dpkg-query -W -f='${Status}' dnsmasq-base 2>/dev/null | grep -q 'install ok installed' && return 0
	info "installation de dnsmasq-base (adresses du Wi-Fi de gestion)"
	if ! apt_journal install --no-install-recommends dnsmasq-base; then
		tail -n 5 "$TMP/apt.log" >&2
		avert "dnsmasq-base non installé : le Wi-Fi de gestion ne donnera pas d'adresse à ses clients"
	fi
}

# installer_ecran_web: the hub Web tab shows the screen of a Chromium
# on the box, in a virtual X server (Recommends of the package). Without them,
# the agent works and the tab answers « navigateur absent ».
installer_ecran_web() {
	_manque=""
	command -v chromium >/dev/null 2>&1 || command -v chromium-browser >/dev/null 2>&1 || _manque=" chromium"
	command -v Xtigervnc >/dev/null 2>&1 || command -v Xvnc >/dev/null 2>&1 || _manque="$_manque tigervnc-standalone-server"
	[ -n "$_manque" ] || return 0
	info "installation de$_manque (onglet Web du hub)"
	# shellcheck disable=SC2086 # package list intended
	if ! apt_journal install --no-install-recommends $_manque; then
		tail -n 5 "$TMP/apt.log" >&2
		avert "$_manque non installé : onglet Web du hub indisponible sur ce boîtier"
	fi
}

# installer_timesyncd: the system helper sets NTP through systemd-timesyncd
# (Recommends of the package), missing from a minimal Debian or from an install
# without recommends. Another NTP daemon (time-daemon) already in place is
# left alone: the hub then shows « NTP : service absent ».
installer_timesyncd() {
	dpkg-query -W -f='${Status}' systemd-timesyncd 2>/dev/null | grep -q 'install ok installed' && return 0
	_autre=$(dpkg-query -W -f='${Package} ${Status} ${Provides}\n' 2>/dev/null |
		awk '/install ok installed/ && /time-daemon/ { print $1; exit }')
	if [ -n "$_autre" ]; then
		avert "systemd-timesyncd absent, $_autre en place : serveurs NTP du hub non appliqués"
		return 0
	fi
	info "installation de systemd-timesyncd (heure du boîtier)"
	if ! apt_journal install --no-install-recommends systemd-timesyncd; then
		tail -n 5 "$TMP/apt.log" >&2
		avert "systemd-timesyncd non installé : serveurs NTP du hub non appliqués"
	fi
}

# charger_wireguard loads the wireguard module (the package declares it at
# boot). A kernel without WireGuard does not stop the install: the agent
# then goes through the hub fallback URL (cause « noyau »).
charger_wireguard() {
	if command -v modprobe >/dev/null 2>&1; then
		modprobe wireguard >/dev/null 2>&1 && _wg=1 || _wg=0
	elif [ -d /sys/module/wireguard ]; then
		_wg=1
	else
		_wg=0
	fi
	if [ "$_wg" = 1 ]; then
		info "module wireguard : chargé"
	else
		avert "module wireguard absent du noyau : pas de tunnel, l'agent passera par l'URL publique du hub"
	fi
}

# fuseau_systeme: current system time zone, UTC by default.
fuseau_systeme() {
	_f=
	if [ -L /etc/localtime ]; then
		_f=$(readlink /etc/localtime | sed -n 's#^.*/zoneinfo/##p')
	fi
	if [ -z "$_f" ] && [ -r /etc/timezone ]; then
		_f=$(head -n 1 /etc/timezone)
	fi
	if [ -n "$_f" ] && (valider_fuseau "$_f") >/dev/null 2>&1; then
		printf '%s' "$_f"
	else
		printf UTC
	fi
}

questions() {
	_rep=
	printf '\nRéglages du boîtier (Entrée : valeur entre crochets)\n' >/dev/tty
	if [ -z "$NOM_HOTE" ]; then
		demander NOM_HOTE "  Nom d'hôte [$(hostname)] : "
		[ -n "$NOM_HOTE" ] && valider_nom_hote "$NOM_HOTE"
	fi
	if [ -z "$FUSEAU" ]; then
		_defaut=$(fuseau_systeme)
		_i=1
		for _f in $FUSEAUX; do
			printf '    %s) %s\n' "$_i" "$_f" >/dev/tty
			_i=$((_i + 1))
		done
		demander _rep "  Fuseau horaire (numéro ou nom) [$_defaut] : "
		case "$_rep" in
		"") FUSEAU=$_defaut ;;
		*[!0-9]*) FUSEAU=$_rep ;;
		*)
			# shellcheck disable=SC2086 # splitting intended
			set -- $FUSEAUX
			[ "$_rep" -ge 1 ] && [ "$_rep" -le $# ] || die "numéro de fuseau hors liste : $_rep"
			eval "FUSEAU=\${$_rep}"
			;;
		esac
		valider_fuseau "$FUSEAU"
	fi
	if [ -z "$SSH_MDP" ]; then
		demander _rep "  SSH par mot de passe (sinon par clé seulement) ? [o/N] : "
		case "$_rep" in
		o | O | oui) SSH_MDP=oui ;;
		*) SSH_MDP=non ;;
		esac
	fi
	if [ -z "$WEB_CLIENT" ]; then
		demander _rep "  Page web du boîtier depuis le réseau client, pour les techniciens ? [O/n] : "
		case "$_rep" in
		n | N | non) WEB_CLIENT=non ;;
		*) WEB_CLIENT=technicien ;;
		esac
	fi
}

appliquer_nom_hote() {
	_actuel=$(cat /etc/hostname 2>/dev/null || hostname)
	if [ "$NOM_HOTE" != "$_actuel" ]; then
		if a_systemd && command -v hostnamectl >/dev/null 2>&1; then
			hostnamectl set-hostname "$NOM_HOTE" || die "hostnamectl set-hostname a échoué"
		else
			printf '%s\n' "$NOM_HOTE" >/etc/hostname
			hostname "$NOM_HOTE" 2>/dev/null || avert "nom d'hôte du noyau inchangé jusqu'au redémarrage"
		fi
		info "nom d'hôte : $NOM_HOTE"
	fi
	# 127.0.1.1: the name resolves without DNS (sudo, NetworkManager).
	if ! grep -Eq "^127\.0\.1\.1[[:space:]]+$NOM_HOTE([[:space:]]|\$)" /etc/hosts 2>/dev/null; then
		if grep -q '^127\.0\.1\.1[[:space:]]' /etc/hosts 2>/dev/null; then
			sed "s/^127\.0\.1\.1[[:space:]].*\$/127.0.1.1	$NOM_HOTE/" /etc/hosts >"$TMP/hosts"
		else
			{ cat /etc/hosts 2>/dev/null || true; printf '127.0.1.1	%s\n' "$NOM_HOTE"; } >"$TMP/hosts"
		fi
		# Rewritten in place: /etc/hosts may be a mount (container).
		cat "$TMP/hosts" >/etc/hosts
		info "/etc/hosts : 127.0.1.1 $NOM_HOTE"
	fi
}

regler_boitier() {
	etape 4/8 "Réglages du boîtier"
	WIFI_SSID=
	WIFI_MDP=
	if [ -e "$INSTALLATION" ]; then
		WIFI_SSID=$(champ_json "$INSTALLATION" wifi_ssid)
		WIFI_MDP=$(champ_json "$INSTALLATION" wifi_mdp)
		_f=$(champ_json "$INSTALLATION" fuseau)
		_s=$(champ_json "$INSTALLATION" ssh_mot_de_passe)
		_w=$(champ_json "$INSTALLATION" web_reseau_client)
		if ! { correspond "$WIFI_SSID" 'Relais-[A-Z0-9]{4}' && correspond "$WIFI_MDP" "[$ALPHABET]{16}" &&
			correspond "$_s" 'true|false' && correspond "$_w" 'technicien|non' &&
			(valider_fuseau "$_f") >/dev/null 2>&1; }; then
			die "$INSTALLATION illisible : le corriger, ou le renommer pour repartir de zéro"
		fi
		[ -n "$FUSEAU" ] || FUSEAU=$_f
		if [ -z "$SSH_MDP" ]; then
			if [ "$_s" = true ]; then SSH_MDP=oui; else SSH_MDP=non; fi
		fi
		[ -n "$WEB_CLIENT" ] || WEB_CLIENT=$_w
	elif interactif; then
		questions
	fi
	[ -n "$NOM_HOTE" ] || NOM_HOTE=$(cat /etc/hostname 2>/dev/null || hostname)
	[ -n "$FUSEAU" ] || FUSEAU=$(fuseau_systeme)
	[ -n "$SSH_MDP" ] || SSH_MDP=non
	[ -n "$WEB_CLIENT" ] || WEB_CLIENT=technicien
	valider_nom_hote "$NOM_HOTE"
	appliquer_nom_hote

	# Secrets: drawn once, kept afterwards.
	SECRET_WIFI=0
	if [ -z "$WIFI_MDP" ]; then
		WIFI_SSID=Relais-$(tirer 4 ABCDEFGHJKLMNPQRSTUVWXYZ23456789)
		WIFI_MDP=$(tirer 16)
		SECRET_WIFI=1
	fi
	_ssh=false
	[ "$SSH_MDP" = oui ] && _ssh=true
	cat >"$TMP/installation.json" <<FIN
{
  "wifi_ssid": "$WIFI_SSID",
  "wifi_mdp": "$WIFI_MDP",
  "fuseau": "$FUSEAU",
  "ssh_mot_de_passe": $_ssh,
  "web_reseau_client": "$WEB_CLIENT"
}
FIN
	install -d -m 0755 "$(dirname "$INSTALLATION")"
	if installer_si_change "$TMP/installation.json" "$INSTALLATION" 0640 "root:$UTILISATEUR"; then
		REGLAGES_CHANGES=1
		info "réglages écrits : $INSTALLATION"
	else
		info "réglages inchangés : $INSTALLATION"
	fi
	info "fuseau $FUSEAU, SSH par mot de passe : $SSH_MDP, page web depuis le réseau client : $WEB_CLIENT"
	info "(appliqués par l'aide système de l'agent ; ceux du hub les remplacent au rattachement)"

	# tech password: drawn as long as the account has none. It goes
	# through the input of chpasswd, never through an argument (ps).
	TECH_MDP=
	case "$(passwd -S tech 2>/dev/null | cut -d ' ' -f 2)" in
	L | NP)
		TECH_MDP=$(tirer 16)
		printf 'tech:%s\n' "$TECH_MDP" | chpasswd || die "mot de passe de tech impossible à poser"
		info "mot de passe de tech : tiré"
		;;
	P) info "mot de passe de tech : déjà posé" ;;
	*) die "compte tech absent : le paquet relais-agent est-il bien installé ?" ;;
	esac

	# The group sudo rule comes from the package (/etc/sudoers.d/relais).
	if [ -n "$TECHNICIEN" ]; then
		if id -nG "$TECHNICIEN" | tr ' ' '\n' | grep -qx "$GROUPE_TECH"; then
			info "technicien : $TECHNICIEN déjà dans le groupe $GROUPE_TECH"
		else
			usermod -a -G "$GROUPE_TECH" "$TECHNICIEN" || die "ajout de $TECHNICIEN au groupe $GROUPE_TECH impossible"
			info "technicien : $TECHNICIEN ajouté au groupe $GROUPE_TECH"
		fi
	fi
}

# agent_relais <args…>: runs the agent as the relais user.
agent_relais() {
	runuser -u "$UTILISATEUR" -- env RELAIS_AGENT_STATE_DIR="$ETAT" "$BINAIRE" "$@"
}

certificat_etiquette() {
	etape 5/8 "Certificat et étiquette"
	if [ -s "$ETAT/web/cert.pem" ]; then
		info "certificat de la page web : déjà tiré"
	elif agent_relais etiquette --certificat </dev/null >"$TMP/certificat.log" 2>&1; then
		info "certificat de la page web : tiré ($ETAT/web/cert.pem)"
		NOUVELLE_ETIQUETTE=1
	else
		avert "cet agent ne tire pas encore le certificat : relancer install.sh après sa mise à jour"
	fi

	if [ -s "$ETIQUETTE" ] && [ "$SECRET_WIFI" = 0 ] && [ "${NOUVELLE_ETIQUETTE:-0}" = 0 ]; then
		info "étiquette : $ETIQUETTE (déjà faite)"
		return 0
	fi
	# The agent writes into a folder of its own; the PDF then goes to root.
	chmod 0711 "$TMP"
	install -d -o "$UTILISATEUR" -g "$UTILISATEUR" -m 0700 "$TMP/etiquette"
	if agent_relais etiquette --pdf "$TMP/etiquette/relais-etiquette.pdf" </dev/null >"$TMP/etiquette.log" 2>&1 &&
		[ -s "$TMP/etiquette/relais-etiquette.pdf" ]; then
		install -m 0600 -o root -g root "$TMP/etiquette/relais-etiquette.pdf" "$ETIQUETTE"
		info "étiquette : $ETIQUETTE"
		ETIQUETTE_FAITE=1
	else
		avert "cet agent ne fait pas encore l'étiquette : plus tard, relais-agent etiquette --pdf $ETIQUETTE"
	fi
}

preparer_appairage() {
	A_APPAIRER=0
	[ "$SANS_APPAIRAGE" = 1 ] && return 0
	if est_appaire && [ "$REAPPAIRER" = 0 ]; then
		return 0
	fi
	if [ -z "$HUB" ] || [ -z "$CODE" ]; then
		interactif || return 0
		_rep=
		demander _rep "Appairer le boîtier à un hub maintenant ? [O/n] : "
		case "$_rep" in
		n | N | non) return 0 ;;
		esac
		printf 'Appairage (code créé dans le hub : Boîtiers → Ajouter)\n' >/dev/tty
		[ -n "$HUB" ] || demander HUB "  URL du hub (https://…) : "
		[ -n "$CODE" ] || demander CODE "  Code d'appairage (masqué) : " secret
		[ -n "$HUB" ] && [ -n "$CODE" ] || die "URL du hub ou code vide"
		valider_hub "$HUB"
	fi
	A_APPAIRER=1
}

appairer() {
	etape 6/8 "Appairage"
	if [ "$A_APPAIRER" = 0 ]; then
		if est_appaire; then
			info "déjà appairé : $(decrire_boitier)"
			if [ -n "$HUB$CODE" ] && [ "$SANS_APPAIRAGE" = 0 ]; then
				info "--hub et --code ignorés : --reappairer pour refaire l'appairage"
			fi
		elif [ "$SANS_APPAIRAGE" = 1 ]; then
			info "ignoré (--sans-appairage)"
		else
			info "pas maintenant : relancer install.sh avec --hub et --code pour appairer"
		fi
		return 0
	fi
	info "hub : $HUB"
	set -- appairer --hub "$HUB" --code-stdin --nom-hote "$NOM_HOTE"
	[ "$HTTP_AUTORISE" = 1 ] && set -- "$@" --insecure-http
	# The code reaches the agent on its standard input (printf is a shell
	# builtin): never as an argument, so never visible in ps.
	if ! printf '%s\n' "$CODE" | agent_relais "$@" >"$TMP/appairage.log" 2>&1; then
		sed 's/^/      /' "$TMP/appairage.log" >&2
		die "appairage refusé ou hub injoignable (code valable 24 h, une seule fois). Relancer avec un nouveau code."
	fi
	sed 's/^/      /' "$TMP/appairage.log"
	APPAIRE=1
}

demarrer() {
	etape 7/8 "Services"
	if ! a_systemd; then
		avert "systemd absent : services ni démarrés ni redémarrés"
		return 0
	fi
	# The package enables and (re)starts its services; here, only what
	# changes for the agent: pairing or install settings.
	if [ "$APPAIRE" = 1 ] || [ "$REGLAGES_CHANGES" = 1 ]; then
		systemctl restart relais-agent || die "systemctl restart relais-agent a échoué"
	fi
	if est_appaire; then
		info "agent activé et démarré"
	else
		info "agent activé et démarré ; il attend l'appairage"
	fi
}

afficher_etat() {
	etape 8/8 "État"
	info "agent : $("$BINAIRE" version)"
	if est_appaire; then
		info "appairage : $(decrire_boitier)"
	else
		info "appairage : aucun"
	fi
	_actif=inconnu
	if a_systemd; then
		if est_appaire; then
			sleep 3
		fi
		_actif=$(systemctl is-active relais-agent 2>/dev/null || true)
		info "service : $_actif"
		if est_appaire; then
			journalctl -u relais-agent -n 5 --no-pager -o cat 2>/dev/null | sed 's/^/        /' || true
		fi
	else
		info "service : non géré (systemd absent)"
	fi

	if [ "$SECRET_WIFI" = 1 ] || [ -n "$TECH_MDP" ]; then
		printf '\n=== À noter maintenant : ces secrets ne seront plus affichés ===\n'
		if [ "$SECRET_WIFI" = 1 ]; then
			printf '  Wi-Fi de gestion : %s\n' "$WIFI_SSID"
			printf '  mot de passe du Wi-Fi : %s\n' "$WIFI_MDP"
		fi
		if [ -n "$TECH_MDP" ]; then
			printf '  mot de passe de tech (SSH, sudo) : %s\n' "$TECH_MDP"
		fi
		if [ "${ETIQUETTE_FAITE:-0}" = 1 ]; then
			printf '  étiquette à imprimer : %s\n' "$ETIQUETTE"
		else
			printf '  étiquette : pas encore faite (relais-agent etiquette --pdf %s)\n' "$ETIQUETTE"
		fi
		printf '================================================================\n'
	fi

	if ! est_appaire; then
		printf '\nPas encore appairé. Plus tard :\n'
		printf '  curl -fsSL https://raw.githubusercontent.com/%s/agent-1.5.1/deploy/install.sh \\\n' "$DEPOT_GITHUB"
		printf '    | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX\n'
	elif a_systemd && [ "$_actif" != active ]; then
		die "le service n'est pas actif : journalctl -u relais-agent -n 50"
	else
		printf '\nBoîtier installé. Journal : journalctl -u relais-agent -f\n'
	fi
}

# refuser_hote_lite: a host carrying the lite agent (relais-agent-lite, or
# installation.json written by install-lite.sh) already has another job;
# this script would take over its network, firewall, SSH server, APT and
# sudo settings. Stops before any step, uninstall included.
refuser_hote_lite() {
	case "$(dpkg-query -W -f='${Status}' relais-agent-lite 2>/dev/null || true)" in
	"" | *" not-installed" | *" config-files") ;;
	*) die "relais-agent-lite est installé : cet hôte a déjà un autre rôle, install.sh n'y touche pas (install-lite.sh, docs/en/lite-install.md)" ;;
	esac
	if [ -f "$INSTALLATION" ] && grep -Eq '"mode"[[:space:]]*:[[:space:]]*"lite"' "$INSTALLATION"; then
		die "$INSTALLATION indique le mode lite : cet hôte a déjà un autre rôle, install.sh n'y touche pas (install-lite.sh, docs/en/lite-install.md)"
	fi
}

main() {
	lire_options "$@"
	[ "$(id -u)" = 0 ] || die "à lancer en root (sudo)"
	refuser_hote_lite
	trap nettoyer EXIT
	trap 'exit 130' INT TERM HUP
	TMP=$(mktemp -d) || die "mktemp -d impossible"

	if [ "$DESINSTALLER" = 1 ]; then
		desinstaller
		return 0
	fi

	valider_options
	REGLAGES_CHANGES=0
	APPAIRE=0
	verifier_systeme
	installer_outils
	installer_paquet
	regler_boitier
	certificat_etiquette
	preparer_appairage
	appairer
	demarrer
	afficher_etat
}

# The whole script is read before it runs: safe with curl … | sh.
main "$@"
