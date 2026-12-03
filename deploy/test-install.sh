#!/usr/bin/env bash
# Teste deploy/install.sh dans un conteneur Debian 13 jetable (sans systemd) :
# installation, idempotence, module wireguard, somme de contrôle, code d'appairage jamais
# affiché, désinstallation qui garde /var/lib/relais.
#
#   make agent && deploy/test-install.sh
#
# Demande docker et l'accès au miroir Debian (apt-get dans le conteneur).
set -euo pipefail

if [[ "${1:-}" != --dans-conteneur ]]; then
	racine="$(cd "$(dirname "$0")/.." && pwd)"
	[[ -x "$racine/bin/relais-agent-linux-amd64" ]] || {
		echo "bin/relais-agent-linux-amd64 absent : lancer make agent" >&2
		exit 2
	}
	if command -v shellcheck >/dev/null; then
		shellcheck "$racine/deploy/install.sh" "$racine/deploy/test-install.sh"
	else
		docker run --rm -v "$racine/deploy:/mnt:ro" koalaman/shellcheck:stable /mnt/install.sh /mnt/test-install.sh
	fi
	echo "ok    shellcheck"
	exec docker run --rm -v "$racine:/src:ro" debian:trixie bash /src/deploy/test-install.sh --dans-conteneur
fi

ok() { printf 'ok    %s\n' "$1"; }
ko() {
	printf 'ÉCHEC %s\n' "$1" >&2
	[[ -f /tmp/sortie ]] && sed 's/^/    | /' /tmp/sortie >&2
	exit 1
}
# installer <args…> : lance le script, sortie dans /tmp/sortie, rend son code.
installer() {
	local rc=0
	sh /src/deploy/install.sh "$@" </dev/null >/tmp/sortie 2>&1 || rc=$?
	return "$rc"
}

bin=/src/bin/relais-agent-linux-amd64

installer --binaire "$bin" --sans-appairage || ko "première installation"
[[ -x /usr/local/bin/relais-agent ]] || ko "binaire non installé"
cmp -s "$bin" /usr/local/bin/relais-agent || ko "binaire installé différent"
[[ " $(id -nG relais) " == *" dialout "* ]] || ko "relais hors du groupe dialout"
[[ "$(stat -c '%U:%G %a' /var/lib/relais)" == "relais:relais 700" ]] || ko "droits de /var/lib/relais : $(stat -c '%U:%G %a' /var/lib/relais)"
cmp -s /src/deploy/relais-agent.service /etc/systemd/system/relais-agent.service || ko "unité installée différente de deploy/relais-agent.service"
grep -q 'systemd absent' /tmp/sortie || ko "systemd absent non signalé"
command -v wg >/dev/null || ko "wireguard-tools non installé"
grep -q 'relais-agent 0' /tmp/sortie || ko "version finale non affichée"
ok "installation depuis un binaire local, sans appairage"

# Module wireguard : chargé et déclaré au démarrage s'il existe ; absent
# du noyau, l'installation continue en le signalant.
printf '#!/bin/sh\nexit 1\n' >/usr/local/sbin/modprobe
chmod 0755 /usr/local/sbin/modprobe
installer --binaire "$bin" --sans-appairage || ko "installation sans module wireguard"
grep -q 'wireguard absent' /tmp/sortie || ko "module wireguard absent non signalé"
[[ ! -e /etc/modules-load.d/relais.conf ]] || ko "module absent déclaré au démarrage"
# shellcheck disable=SC2016 # $1 est pour le faux modprobe
printf '#!/bin/sh\n[ "$1" = wireguard ]\n' >/usr/local/sbin/modprobe
installer --binaire "$bin" --sans-appairage || ko "installation avec module wireguard"
[[ "$(cat /etc/modules-load.d/relais.conf)" == wireguard ]] || ko "module wireguard non déclaré au démarrage"
grep -q 'module wireguard : chargé' /tmp/sortie || ko "module wireguard chargé non annoncé"
ok "module wireguard chargé, ou absence signalée"

# Mode technicien en SSH : sudo absent, règle non posée et absence signalée ;
# sudo présent, un membre de relais-tech lance « relais-agent technicien »
# sous relais, et rien d'autre.
grep -q 'sudo absent' /tmp/sortie || ko "sudo absent non signalé"
[[ ! -e /etc/sudoers.d/relais-agent ]] || ko "règle sudo posée sans sudo"
DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends sudo >/dev/null 2>&1 || ko "apt-get install sudo"
useradd --create-home tech
installer --binaire "$bin" --sans-appairage --technicien tech || ko "installation avec --technicien"
[[ "$(stat -c '%U:%G %a' /etc/sudoers.d/relais-agent)" == "root:root 440" ]] || ko "droits de la règle sudo : $(stat -c '%U:%G %a' /etc/sudoers.d/relais-agent)"
visudo -c >/dev/null || ko "sudoers invalide"
[[ " $(id -nG tech) " == *" relais-tech "* ]] || ko "tech hors du groupe relais-tech"
runuser -u tech -- sudo -n -u relais /usr/local/bin/relais-agent technicien --liste >/tmp/liste 2>&1 || ko "technicien --liste refusé : $(cat /tmp/liste)"
grep -q IDENTIFIANT /tmp/liste || ko "liste des techniciens non affichée"
runuser -u tech -- sudo -n -u relais /usr/local/bin/relais-agent version >/dev/null 2>&1 && ko "sudo permet une autre commande"
runuser -u tech -- sudo -n /usr/local/bin/relais-agent technicien --liste >/dev/null 2>&1 && ko "sudo permet la commande en root"
useradd --create-home autre
runuser -u autre -- sudo -n -u relais /usr/local/bin/relais-agent technicien --liste >/dev/null 2>&1 && ko "sudo permis hors du groupe relais-tech"
ok "relais-agent technicien par sudo, sous relais, pour relais-tech seulement"

# Relance : rien ne casse, l'état est gardé, un boîtier appairé n'est pas
# réappairé (le hub injoignable ferait échouer un appairage).
printf '{\n  "boitier_id": 42,\n  "nom": "Relais-42",\n  "jeton": "x"\n}\n' >/var/lib/relais/agent.json
chown relais:relais /var/lib/relais/agent.json
installer --binaire "$bin" --hub http://127.0.0.1:9 --code AAAA-BBBB || ko "relance sur un boîtier appairé"
grep -q 'déjà appairé' /tmp/sortie || ko "« déjà appairé » non annoncé"
grep -q '42' /tmp/sortie || ko "ID du boîtier non affiché"
grep -q '"jeton": "x"' /var/lib/relais/agent.json || ko "agent.json modifié"
ok "relance idempotente, pas de réappairage"

# Le code ne sort jamais, même quand l'appairage échoue.
if installer --binaire "$bin" --hub http://127.0.0.1:9 --code SECR-ETXX --reappairer; then
	ko "réappairage contre un hub injoignable accepté"
fi
grep -q 'SECR-ETXX' /tmp/sortie && ko "code d'appairage affiché"
grep -q 'appairage' /tmp/sortie || ko "échec d'appairage non expliqué"
grep -q '"jeton": "x"' /var/lib/relais/agent.json || ko "agent.json modifié par un appairage raté"
ok "code jamais affiché, échec d'appairage expliqué"

# Sans --hub ni terminal : refus clair.
mv /var/lib/relais/agent.json /var/lib/relais/agent.json.essai
if installer --binaire "$bin"; then
	ko "installation sans --hub ni --code acceptée"
fi
grep -q -- '--hub' /tmp/sortie || ko "options manquantes non nommées"
ok "--hub et --code exigés sans terminal"

# Téléchargement : somme vérifiée, binaire faux refusé.
mkdir -p /srv/rel/agent-9.9.9
cp "$bin" /srv/rel/agent-9.9.9/relais-agent-linux-amd64
(cd /srv/rel/agent-9.9.9 && sha256sum relais-agent-linux-amd64 >SHA256SUMS)
RELAIS_INSTALL_DEPOT=file:///srv/rel installer --version 9.9.9 --sans-appairage || ko "installation depuis une release"
grep -q 'somme vérifiée' /tmp/sortie || ko "somme non annoncée"
RELAIS_INSTALL_DEPOT=file:///srv/rel installer --version agent-9.9.9 --sans-appairage || ko "--version avec préfixe agent-"
printf 'faux' >>/srv/rel/agent-9.9.9/relais-agent-linux-amd64
if RELAIS_INSTALL_DEPOT=file:///srv/rel installer --version 9.9.9 --sans-appairage; then
	ko "binaire à la somme fausse accepté"
fi
grep -qi 'somme' /tmp/sortie || ko "somme fausse non expliquée"
cmp -s "$bin" /usr/local/bin/relais-agent || ko "binaire remplacé malgré la somme fausse"
ok "somme de contrôle vérifiée"

# Le code passe à l'agent par l'entrée standard, jamais en argument (ps).
cat >/tmp/faux-agent <<'FIN'
#!/bin/sh
case "$1" in
version) echo "relais-agent 0.0.0-faux (amd64)" ;;
appairer) printf '%s\n' "$*" >/tmp/appel-args; cat >/tmp/appel-entree ;;
esac
FIN
chmod 0755 /tmp/faux-agent
installer --binaire /tmp/faux-agent --hub http://hub.example.test --code SECR-ETXX --reappairer || ko "appairage par le faux agent"
grep -q -- '--code-stdin' /tmp/appel-args || ko "agent appelé sans --code-stdin : $(cat /tmp/appel-args)"
grep -q 'SECR-ETXX' /tmp/appel-args && ko "code passé en argument à l'agent"
[[ "$(cat /tmp/appel-entree)" == SECR-ETXX ]] || ko "code non reçu sur l'entrée standard"
ok "code passé à l'agent par l'entrée standard"

# Le code peut venir de l'environnement : jamais visible dans ps.
RELAIS_PAIRING_CODE=ENVI-RONX installer --binaire /tmp/faux-agent --hub http://hub.example.test --reappairer || ko "appairage avec RELAIS_PAIRING_CODE"
grep -q 'ENVI-RONX' /tmp/appel-args && ko "code de l'environnement passé en argument à l'agent"
grep -q 'ENVI-RONX' /tmp/sortie && ko "code de l'environnement affiché"
[[ "$(cat /tmp/appel-entree)" == ENVI-RONX ]] || ko "code de l'environnement non reçu : $(cat /tmp/appel-entree)"
ok "code d'appairage lu dans RELAIS_PAIRING_CODE"

# Désinstallation : binaire et unité retirés, état gardé.
echo garde >/var/lib/relais/temoin
installer --desinstaller || ko "désinstallation"
[[ ! -e /usr/local/bin/relais-agent ]] || ko "binaire resté"
[[ ! -e /etc/systemd/system/relais-agent.service ]] || ko "unité restée"
[[ ! -e /etc/modules-load.d/relais.conf ]] || ko "déclaration du module wireguard restée"
[[ ! -e /etc/sudoers.d/relais-agent ]] || ko "règle sudo restée"
[[ "$(cat /var/lib/relais/temoin)" == garde ]] || ko "/var/lib/relais touché"
grep -q '/var/lib/relais' /tmp/sortie || ko "conservation de /var/lib/relais non annoncée"
installer --desinstaller || ko "seconde désinstallation"
ok "désinstallation qui garde /var/lib/relais"

echo "install.sh OK"
