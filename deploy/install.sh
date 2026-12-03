#!/bin/sh
# Installe, met à jour ou désinstalle l'agent Relais sur un boîtier
# (Debian 13 / Raspberry Pi OS, arm64, armv7 ou amd64). À lancer en root :
#
#   curl -fsSL https://raw.githubusercontent.com/Ops-Lorva/relais/main/deploy/install.sh \
#     | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX
#
# Relancé, il met le binaire à jour sans réappairer un boîtier déjà appairé
# (sauf --reappairer). Il ne supprime jamais /var/lib/relais.
# Le code d'appairage n'est jamais affiché. Pour qu'il n'apparaisse pas non
# plus dans ps, le donner par RELAIS_PAIRING_CODE plutôt que par --code :
#
#   RELAIS_PAIRING_CODE=XXXX-XXXX sudo --preserve-env=RELAIS_PAIRING_CODE \
#     sh install.sh --hub https://relais.example.com
#
# RELAIS_INSTALL_DEPOT (tests) remplace l'URL de téléchargement des Releases.
set -eu

DEPOT_GITHUB=Ops-Lorva/relais
DEPOT="${RELAIS_INSTALL_DEPOT:-https://github.com/$DEPOT_GITHUB/releases/download}"
BINAIRE=/usr/local/bin/relais-agent
UNITE=/etc/systemd/system/relais-agent.service
ETAT=/var/lib/relais
UTILISATEUR=relais
MODULES=/etc/modules-load.d/relais.conf
SUDOERS=/etc/sudoers.d/relais-agent
GROUPE_TECH=relais-tech

usage() {
	cat <<'FIN'
Usage : install.sh [options]

  --hub <url>          URL du hub (https://relais.example.com)
  --code <code>        code d'appairage (Boîtiers → Ajouter dans le hub) ;
                       défaut : variable d'environnement RELAIS_PAIRING_CODE
  --nom-hote <nom>     nom d'hôte annoncé au hub (défaut : celui du système)
  --version <X.Y.Z>    version de l'agent (défaut : dernière Release agent-*)
  --binaire <fichier>  installe ce binaire local au lieu de le télécharger
  --technicien <compte>  ajoute ce compte du boîtier au groupe relais-tech :
                       « sudo -u relais relais-agent technicien » en SSH
  --sans-appairage     n'appaire pas (à faire plus tard)
  --reappairer         appaire même si le boîtier l'est déjà
  --sans-systemd       n'active pas le service (conteneur, chroot)
  --desinstaller       retire le service et le binaire, garde /var/lib/relais
  -h, --help           cette aide

Sans --hub ou --code, le script les demande s'il a un terminal.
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
BINAIRE_LOCAL=
TECHNICIEN=
SANS_APPAIRAGE=0
REAPPAIRER=0
SANS_SYSTEMD=0
DESINSTALLER=0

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
		--binaire) valeur "$@"; BINAIRE_LOCAL=$2; shift ;;
		--binaire=*) BINAIRE_LOCAL=${1#*=} ;;
		--technicien) valeur "$@"; TECHNICIEN=$2; shift ;;
		--technicien=*) TECHNICIEN=${1#*=} ;;
		--sans-appairage) SANS_APPAIRAGE=1 ;;
		--reappairer) REAPPAIRER=1 ;;
		--sans-systemd) SANS_SYSTEMD=1 ;;
		--desinstaller) DESINSTALLER=1 ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "option inconnue : $1" ;;
		esac
		shift
	done
	VERSION=${VERSION#agent-}
	VERSION=${VERSION#v}
}

# --- utilitaires ---------------------------------------------------------

TMP=
STTY_A_RETABLIR=0
nettoyer() {
	if [ "$STTY_A_RETABLIR" = 1 ]; then
		stty echo </dev/tty 2>/dev/null || true
	fi
	if [ -n "$TMP" ]; then
		rm -rf "$TMP"
	fi
	# Un .new laissé par une installation interrompue.
	if [ -e "$BINAIRE.new" ]; then
		rm -f "$BINAIRE.new"
	fi
}

# Dans un sous-shell : sous dash, une redirection ratée sur « : » ferait
# sortir le script.
a_un_terminal() {
	(: </dev/tty) 2>/dev/null
}

# demander <variable> <invite> [secret] : lit une valeur sur le terminal.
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

# champ_etat <champ> : lit un champ simple de agent.json.
champ_etat() {
	sed -n "s/^[[:space:]]*\"$1\":[[:space:]]*\"\{0,1\}\([^\",]*\)\"\{0,1\},\{0,1\}[[:space:]]*\$/\1/p" "$ETAT/agent.json" 2>/dev/null | head -n 1
}

decrire_boitier() {
	_id=$(champ_etat boitier_id)
	_nom=$(champ_etat nom)
	printf 'boîtier %s (%s)' "${_id:-?}" "${_nom:-sans nom}"
}

telecharger() {
	curl -fsSL --retry 3 --connect-timeout 15 -o "$2" "$1"
}

# derniere_version : dernière Release agent-X.Y.Z publiée (pas les hub-*).
derniere_version() {
	_v=
	if curl -fsSL --connect-timeout 15 -H 'Accept: application/vnd.github+json' \
		-o "$TMP/releases.json" "https://api.github.com/repos/$DEPOT_GITHUB/releases?per_page=100" 2>/dev/null; then
		_v=$(tr ',{}' '[\n*]' <"$TMP/releases.json" |
			sed -n 's/^[[:space:]]*"tag_name":[[:space:]]*"agent-\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)"[[:space:]]*$/\1/p' |
			sort -V | tail -n 1)
	fi
	if [ -z "$_v" ]; then
		# API indisponible (quota) : « latest » ne vaut que s'il pointe un agent-*.
		_url=$(curl -fsSI -o /dev/null -w '%{redirect_url}' --connect-timeout 15 \
			"https://github.com/$DEPOT_GITHUB/releases/latest" 2>/dev/null || true)
		case "$_url" in
		*/tag/agent-*) _v=${_url##*/tag/agent-} ;;
		esac
	fi
	printf '%s' "$_v"
}

# --- désinstallation -----------------------------------------------------

desinstaller() {
	etape 1/2 "Service"
	if a_systemd; then
		if systemctl list-unit-files relais-agent.service >/dev/null 2>&1; then
			systemctl disable --now relais-agent >/dev/null 2>&1 || true
			info "service arrêté et désactivé"
		fi
	else
		avert "systemd absent : rien à arrêter"
	fi
	if [ -e "$UNITE" ]; then
		rm -f "$UNITE"
		info "unité retirée : $UNITE"
	fi
	if a_systemd; then
		systemctl daemon-reload
		systemctl reset-failed relais-agent >/dev/null 2>&1 || true
	fi
	if [ -e "$MODULES" ]; then
		rm -f "$MODULES"
		info "déclaration du module wireguard retirée : $MODULES"
	fi
	if [ -e "$SUDOERS" ]; then
		rm -f "$SUDOERS"
		info "règle sudo retirée : $SUDOERS"
	fi

	etape 2/2 "Binaire"
	if [ -e "$BINAIRE" ]; then
		rm -f "$BINAIRE"
		info "binaire retiré : $BINAIRE"
	else
		info "binaire déjà absent"
	fi

	printf '\nAgent désinstallé. Conservés : %s (identité et appairage du boîtier) et l'\''utilisateur %s.\n' "$ETAT" "$UTILISATEUR"
	printf 'Une réinstallation reprend le même appairage.\n'
}

# --- installation --------------------------------------------------------

# champ_os <variable> : lit une variable de /etc/os-release.
champ_os() {
	(
		# shellcheck disable=SC1091
		. /etc/os-release
		eval "printf '%s' \"\${$1:-}\""
	)
}

verifier_systeme() {
	etape 1/7 "Système"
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
	armhf | armv7l | armv8l) ARCH=armv7 ;;
	*) die "architecture $_arch non prise en charge (amd64, arm64, armhf)" ;;
	esac
	info "architecture : $ARCH"

	command -v runuser >/dev/null 2>&1 || die "runuser absent (paquet util-linux)"
	if a_systemd; then
		info "systemd : présent"
	elif [ "$SANS_SYSTEMD" = 1 ]; then
		avert "--sans-systemd : unité écrite, service ni activé ni démarré"
	else
		avert "systemd absent : unité écrite, service ni activé ni démarré"
	fi
}

preparer_appairage() {
	A_APPAIRER=0
	[ "$SANS_APPAIRAGE" = 1 ] && return 0
	if est_appaire && [ "$REAPPAIRER" = 0 ]; then
		return 0
	fi
	A_APPAIRER=1
	if [ -z "$HUB" ] || [ -z "$CODE" ]; then
		a_un_terminal || die "--hub et --code sont obligatoires (ou --sans-appairage pour appairer plus tard)"
		printf '\nAppairage (code créé dans le hub : Boîtiers → Ajouter)\n' >/dev/tty
		[ -n "$HUB" ] || demander HUB "  URL du hub (https://…) : "
		[ -n "$CODE" ] || demander CODE "  Code d'appairage (masqué) : " secret
		[ -n "$HUB" ] && [ -n "$CODE" ] || die "URL du hub ou code vide"
	fi
	case "$HUB" in
	https://* | http://*) ;;
	*) die "--hub doit commencer par https:// : $HUB" ;;
	esac
}

installer_dependances() {
	etape 2/7 "Dépendances"
	_manque=
	# wireguard-tools : « wg show relais0 » pour le diagnostic sur place.
	for _p in ca-certificates curl wireguard-tools; do
		dpkg-query -W -f='${Status}' "$_p" 2>/dev/null | grep -q 'install ok installed' || _manque="$_manque $_p"
	done
	if [ -z "$_manque" ]; then
		info "ca-certificates, curl et wireguard-tools déjà présents"
	else
		info "installation de :$_manque"
		# shellcheck disable=SC2086 # liste de paquets voulue
		if ! { DEBIAN_FRONTEND=noninteractive apt-get update -q &&
			DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends $_manque; } \
			</dev/null >"$TMP/apt.log" 2>&1; then
			tail -n 15 "$TMP/apt.log" >&2
			die "apt-get n'a pas pu installer$_manque"
		fi
	fi
	charger_wireguard
}

# charger_wireguard charge le module wireguard et le déclare au démarrage.
# Un noyau sans WireGuard n'empêche pas l'installation : l'agent passe
# alors par l'URL de secours du hub (cause « noyau »).
charger_wireguard() {
	if command -v modprobe >/dev/null 2>&1; then
		modprobe wireguard >/dev/null 2>&1 && _wg=1 || _wg=0
	elif [ -d /sys/module/wireguard ]; then
		_wg=1
	else
		_wg=0
	fi
	if [ "$_wg" = 0 ]; then
		avert "module wireguard absent du noyau : pas de tunnel, l'agent passera par l'URL publique du hub"
		return 0
	fi
	mkdir -p "$(dirname "$MODULES")"
	if [ "$(cat "$MODULES" 2>/dev/null || true)" != wireguard ]; then
		printf 'wireguard\n' >"$MODULES"
	fi
	info "module wireguard : chargé, déclaré dans $MODULES"
}

installer_binaire() {
	etape 3/7 "Binaire"
	_fichier=relais-agent-linux-$ARCH
	if [ -n "$BINAIRE_LOCAL" ]; then
		[ -f "$BINAIRE_LOCAL" ] || die "--binaire : $BINAIRE_LOCAL introuvable"
		cp "$BINAIRE_LOCAL" "$TMP/$_fichier"
		info "binaire local : $BINAIRE_LOCAL (pas de somme à vérifier)"
	else
		if [ -z "$VERSION" ]; then
			VERSION=$(derniere_version)
			[ -n "$VERSION" ] || die "dernière Release agent-* introuvable (GitHub injoignable ?) : préciser --version X.Y.Z"
		fi
		_base="$DEPOT/agent-$VERSION"
		info "version : agent-$VERSION"
		telecharger "$_base/$_fichier" "$TMP/$_fichier" || die "téléchargement de $_base/$_fichier impossible"
		telecharger "$_base/SHA256SUMS" "$TMP/SHA256SUMS" || die "téléchargement de $_base/SHA256SUMS impossible"
		_attendu=$(awk -v f="$_fichier" '$2 == f || $2 == "*" f { print $1; exit }' "$TMP/SHA256SUMS")
		[ -n "$_attendu" ] || die "$_fichier absent de SHA256SUMS"
		_obtenu=$(sha256sum "$TMP/$_fichier" | cut -d ' ' -f 1)
		[ "$_attendu" = "$_obtenu" ] || die "somme SHA-256 de $_fichier fausse (attendue $_attendu, obtenue $_obtenu) : rien n'est installé"
		info "somme vérifiée : $_obtenu"
	fi

	# Posé à côté puis renommé : le service en cours garde l'ancien jusqu'au
	# redémarrage. Lancé une fois avant, pour écarter une mauvaise architecture.
	install -m 0755 "$TMP/$_fichier" "$BINAIRE.new"
	"$BINAIRE.new" version >/dev/null 2>&1 || die "le binaire ne se lance pas sur ce boîtier (architecture $ARCH ?)"
	if [ -e "$BINAIRE" ] && cmp -s "$BINAIRE.new" "$BINAIRE"; then
		rm -f "$BINAIRE.new"
		info "déjà à jour : $("$BINAIRE" version)"
	else
		mv -f "$BINAIRE.new" "$BINAIRE"
		CHANGE=1
		info "installé : $("$BINAIRE" version)"
	fi
}

# Copie de deploy/relais-agent.service (test-install.sh vérifie l'égalité).
ecrire_unite() {
	cat <<'FIN'
[Unit]
Description=Agent Relais du boîtier
Wants=network-online.target
After=network-online.target
# Pas appairé : le service ne démarre pas, au lieu de boucler toutes les 5 s.
ConditionPathExists=/var/lib/relais/agent.json

[Service]
User=relais
Group=relais
SupplementaryGroups=dialout
# Interface WireGuard relais0 et ports TFTP (69) et HTTP (8069) des
# fichiers préparés, sans être root.
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_BIND_SERVICE
Environment=RELAIS_AGENT_STATE_DIR=/var/lib/relais
ExecStart=/usr/local/bin/relais-agent
Restart=always
RestartSec=5
StateDirectory=relais
StateDirectoryMode=0700
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
FIN
}

installer_compte() {
	etape 4/7 "Utilisateur, état, unité et sudo"
	getent group dialout >/dev/null || groupadd --system dialout || die "création du groupe dialout impossible"
	if getent passwd "$UTILISATEUR" >/dev/null; then
		info "utilisateur $UTILISATEUR : existant"
	else
		useradd --system --user-group --home-dir "$ETAT" --no-create-home \
			--shell /usr/sbin/nologin --groups dialout "$UTILISATEUR" ||
			die "création de l'utilisateur $UTILISATEUR impossible"
		info "utilisateur $UTILISATEUR : créé"
	fi
	case " $(id -nG "$UTILISATEUR") " in
	*" dialout "*) ;;
	*) usermod -a -G dialout "$UTILISATEUR" || die "ajout de $UTILISATEUR au groupe dialout impossible" ;;
	esac
	install -d -o "$UTILISATEUR" -g "$UTILISATEUR" -m 0700 "$ETAT" || die "création de $ETAT impossible"
	info "état : $ETAT (0700)"

	mkdir -p "$(dirname "$UNITE")"
	ecrire_unite >"$TMP/unite"
	if [ -e "$UNITE" ] && cmp -s "$TMP/unite" "$UNITE"; then
		info "unité : à jour"
	else
		install -m 0644 "$TMP/unite" "$UNITE"
		CHANGE=1
		info "unité : $UNITE"
		if a_systemd; then
			systemctl daemon-reload
		fi
	fi
	installer_technicien
}

# ecrire_sudoers : les membres de relais-tech lancent « relais-agent
# technicien » sous l'utilisateur relais (jamais en root), et rien d'autre.
ecrire_sudoers() {
	cat <<FIN
# Installé par install.sh de Relais. Un membre du groupe $GROUPE_TECH entre en
# mode technicien (identifiant puis PIN) sous l'utilisateur $UTILISATEUR :
#   sudo -u $UTILISATEUR $BINAIRE technicien
Defaults!$BINAIRE env_keep += "SSH_CONNECTION"
%$GROUPE_TECH ALL=($UTILISATEUR) NOPASSWD: $BINAIRE technicien, $BINAIRE technicien --liste
FIN
}

installer_technicien() {
	getent group "$GROUPE_TECH" >/dev/null || groupadd --system "$GROUPE_TECH" ||
		die "création du groupe $GROUPE_TECH impossible"
	if [ -n "$TECHNICIEN" ]; then
		getent passwd "$TECHNICIEN" >/dev/null || die "--technicien : compte $TECHNICIEN inconnu sur ce boîtier"
		usermod -a -G "$GROUPE_TECH" "$TECHNICIEN" || die "ajout de $TECHNICIEN au groupe $GROUPE_TECH impossible"
		info "technicien : $TECHNICIEN ajouté au groupe $GROUPE_TECH"
	fi
	if ! command -v visudo >/dev/null 2>&1 || [ ! -d "$(dirname "$SUDOERS")" ]; then
		avert "sudo absent : « relais-agent technicien » réservé à root (apt-get install sudo, puis relancer)"
		return 0
	fi
	ecrire_sudoers >"$TMP/sudoers"
	visudo -cqf "$TMP/sudoers" >/dev/null 2>&1 || die "règle sudo refusée par visudo"
	if [ -e "$SUDOERS" ] && cmp -s "$TMP/sudoers" "$SUDOERS"; then
		info "règle sudo : à jour"
	else
		install -m 0440 -o root -g root "$TMP/sudoers" "$SUDOERS"
		info "règle sudo : $SUDOERS (groupe $GROUPE_TECH)"
	fi
}

appairer() {
	etape 5/7 "Appairage"
	if [ "$SANS_APPAIRAGE" = 1 ]; then
		if est_appaire; then
			info "déjà appairé : $(decrire_boitier)"
		else
			info "ignoré (--sans-appairage)"
		fi
		return 0
	fi
	if [ "$A_APPAIRER" = 0 ]; then
		info "déjà appairé : $(decrire_boitier)"
		if [ -n "$HUB$CODE" ]; then
			info "--hub et --code ignorés : --reappairer pour refaire l'appairage"
		fi
		return 0
	fi
	info "hub : $HUB"
	set -- appairer --hub "$HUB" --code-stdin
	if [ -n "$NOM_HOTE" ]; then
		set -- "$@" --nom-hote "$NOM_HOTE"
	fi
	# Le code passe à l'agent par son entrée standard (printf est interne au
	# shell) : jamais en argument, donc jamais visible dans ps.
	if ! printf '%s\n' "$CODE" |
		runuser -u "$UTILISATEUR" -- env RELAIS_AGENT_STATE_DIR="$ETAT" "$BINAIRE" "$@" \
			>"$TMP/appairage.log" 2>&1; then
		sed 's/^/      /' "$TMP/appairage.log" >&2
		die "appairage refusé ou hub injoignable (code valable 24 h, une seule fois). Relancer avec un nouveau code."
	fi
	sed 's/^/      /' "$TMP/appairage.log"
	CHANGE=1
}

demarrer() {
	etape 6/7 "Service"
	if ! a_systemd; then
		avert "systemd absent : service ni activé ni démarré"
		return 0
	fi
	# Binaire, unité ou appairage changés : redémarrage ; sinon on ne touche
	# pas à un service qui tourne.
	if [ "$CHANGE" = 1 ] && est_appaire; then
		systemctl enable relais-agent >/dev/null 2>&1 || die "systemctl enable relais-agent a échoué"
		systemctl restart relais-agent || die "systemctl restart relais-agent a échoué"
	else
		systemctl enable --now relais-agent >/dev/null 2>&1 || die "systemctl enable --now relais-agent a échoué"
	fi
	if est_appaire; then
		info "activé et démarré"
	else
		info "activé ; il démarrera une fois le boîtier appairé"
	fi
}

afficher_etat() {
	etape 7/7 "État"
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

	if ! est_appaire; then
		printf '\nPas encore appairé. Plus tard :\n'
		printf '  curl -fsSL https://raw.githubusercontent.com/%s/main/deploy/install.sh \\\n' "$DEPOT_GITHUB"
		printf '    | sudo sh -s -- --hub https://relais.example.com --code XXXX-XXXX\n'
	elif a_systemd && [ "$_actif" != active ]; then
		die "le service n'est pas actif : journalctl -u relais-agent -n 50"
	else
		printf '\nAgent installé. Journal : journalctl -u relais-agent -f\n'
	fi
}

main() {
	lire_options "$@"
	[ "$(id -u)" = 0 ] || die "à lancer en root (sudo)"
	trap nettoyer EXIT
	trap 'exit 130' INT TERM HUP
	TMP=$(mktemp -d) || die "mktemp -d impossible"

	if [ "$DESINSTALLER" = 1 ]; then
		desinstaller
		return 0
	fi

	CHANGE=0
	verifier_systeme
	preparer_appairage
	installer_dependances
	installer_binaire
	installer_compte
	appairer
	demarrer
	afficher_etat
}

# Tout le script est lu avant de s'exécuter : sûr avec curl … | sh.
main "$@"
