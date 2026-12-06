#!/usr/bin/env bash
# Recette d'un boîtier Relais installé, lancée en root SUR le boîtier.
# Lecture seule : rien n'est écrit ni activé, sauf avec --profil-essai.
#
#   sudo scripts/recette-boitier.sh [--eth <interface>] [--profil-essai <nom>]
#
# --eth           interface du réseau client (défaut : eth0)
# --profil-essai  active le profil <nom> (préparé sans passerelle, sur une
#                 interface sans lien) et vérifie le retour au précédent en
#                 moins de 120 s. Il change le réseau du boîtier : jamais sur
#                 l'interface qui porte l'accès d'administration.
#
# Chaque vérification imprime « ok », « ÉCART » ou « sauté » (et pourquoi) ;
# le code de sortie compte les écarts.
set -uo pipefail

ETH=eth0
PROFIL_ESSAI=
while [[ $# -gt 0 ]]; do
	case "$1" in
	--eth) ETH=${2:?--eth <interface>}; shift ;;
	--profil-essai) PROFIL_ESSAI=${2:?--profil-essai <nom>}; shift ;;
	-h | --help) sed -n '2,14p' "$0"; exit 0 ;;
	*) echo "option inconnue : $1" >&2; exit 2 ;;
	esac
	shift
done
[[ $(id -u) == 0 ]] || { echo "à lancer en root (sudo)" >&2; exit 2; }

ECARTS=0
ok() { printf 'ok     %s\n' "$1"; }
ko() { printf 'ÉCART  %s\n' "$1"; ECARTS=$((ECARTS + 1)); }
saute() { printf 'sauté  %s\n' "$1"; }
verifier() { # verifier <libellé> <commande…>
	local quoi=$1
	shift
	if "$@" >/dev/null 2>&1; then ok "$quoi"; else ko "$quoi"; fi
}

SOCKET=/run/relais/agent.sock
ETAT=${RELAIS_AGENT_STATE_DIR:-/var/lib/relais}

# api <op> [args JSON] : appel de l'API locale (socket Unix, JSON ligne à
# ligne) ; imprime la valeur, rend 1 sur erreur.
api() {
	python3 -I - "$SOCKET" "$1" "${2:-}" <<'FIN'
import json, socket, sys
chemin, op, args = sys.argv[1], sys.argv[2], sys.argv[3]
q = {"op": op}
if args:
    q["args"] = json.loads(args)
s = socket.socket(socket.AF_UNIX)
s.settimeout(15)
s.connect(chemin)
s.sendall((json.dumps(q) + "\n").encode())
r = json.loads(s.makefile().readline())
if r.get("erreur"):
    print(r["erreur"], file=sys.stderr)
    sys.exit(1)
print(json.dumps(r.get("valeur")))
FIN
}

# --- Paquet et services ---------------------------------------------------
if v=$(dpkg-query -W -f='${Status} ${Version}' relais-agent 2>/dev/null) && [[ $v == "install ok installed"* ]]; then
	ok "paquet relais-agent ${v##* } ($(relais-agent version 2>/dev/null))"
else
	ko "paquet relais-agent non installé"
fi
verifier "service relais-agent actif" systemctl is-active --quiet relais-agent
verifier "relais-systeme.path actif" systemctl is-active --quiet relais-systeme.path
if [[ -r $ETAT/systeme/resultat.json ]]; then
	if jq -e '.ok == true' "$ETAT/systeme/resultat.json" >/dev/null 2>&1; then
		ok "aide système : dernière demande appliquée"
	else
		ko "aide système : $(jq -c . "$ETAT/systeme/resultat.json" 2>/dev/null)"
	fi
else
	ko "aide système : pas de resultat.json"
fi

# --- Scripts et mise à jour de l'agent (jalon 5) -----------------------------
version=$(relais-agent version 2>/dev/null | awk '{ print $2 }')
if [[ -n $version ]] && dpkg --compare-versions "$version" ge 0.5.0; then
	ok "relais-agent version $version (0.5.0 au moins)"
else
	ko "relais-agent version « ${version:-?} », 0.5.0 au moins attendue"
fi
droits=$(stat -c '%U:%G %a' /var/lib/relais-maj 2>/dev/null)
if [[ $droits == "root:root 755" ]]; then ok "/var/lib/relais-maj root:root 0755"; else ko "/var/lib/relais-maj : « ${droits:-absent} », root:root 755 attendu"; fi
if [[ -e $ETAT/confiance.json ]]; then
	verifier "copie root des clés de confiance" test -s /var/lib/relais-maj/confiance.json
else
	saute "copie root des clés de confiance : aucune clé reçue du hub"
fi
for u in relais-script@.service relais-script-reseau@.service relais-maj.path relais-maj.service relais-maj-confiance.path relais-maj-confiance.service; do
	verifier "unité $u installée" test -n "$(systemctl list-unit-files --no-legend "$u" 2>/dev/null)"
done
verifier "relais-maj.path actif" systemctl is-active --quiet relais-maj.path
verifier "relais-maj-confiance.path actif" systemctl is-active --quiet relais-maj-confiance.path
# Purge des dossiers d'exécution : à partir de la 1.0.1, absente avant.
if [[ -n $(systemctl list-unit-files --no-legend relais-executions-purge.timer 2>/dev/null) ]]; then
	verifier "relais-executions-purge.timer actif" systemctl is-active --quiet relais-executions-purge.timer
else
	saute "relais-executions-purge.timer : absent (boîtier d'avant la 1.0.1)"
fi
# Analyse du fichier d'unité seul : aucune instance n'est démarrée.
if expo=$(systemd-analyze security --no-pager relais-script@recette.service 2>/dev/null | tail -n1) && [[ -n $expo ]]; then
	ok "relais-script@ : ${expo#→ }"
else
	ko "systemd-analyze security relais-script@recette.service en échec"
fi
verifier "sudoers valides (visudo -c, /etc/sudoers.d compris)" visudo -c

# --- Opérations préparées (jalon 6) -----------------------------------------
if [[ -n $version ]] && dpkg --compare-versions "$version" ge 0.6.0; then
	ok "relais-agent $version : opérations préparées (0.6.0 au moins)"
else
	ko "relais-agent version « ${version:-?} », 0.6.0 au moins attendue pour les opérations préparées"
fi
ops=$ETAT/operations.json
if [[ -e $ops ]]; then
	droits=$(stat -c '%U %a' "$ops" 2>/dev/null)
	if [[ $droits == "relais 600" ]]; then ok "$ops relais 0600"; else ko "$ops : « $droits », relais 600 attendu"; fi
	# Jamais de secret gardé : aucun champ secrets, aucune variable RELAIS_*.
	if jq -e 'type == "array" and all(.[]; has("secrets") | not)' "$ops" >/dev/null 2>&1 && ! grep -q 'RELAIS_' "$ops"; then
		ok "opérations gardées sans secret : $(jq -r '[.[] | "\(.id) \(.etat)"] | join(", ")' "$ops")"
	else
		ko "$ops illisible ou porteur d'un secret"
	fi
else
	saute "opérations gardées : aucune opération reçue du hub"
fi

# --- Pare-feu ---------------------------------------------------------------
if regles=$(nft list table inet relais 2>/dev/null); then
	ok "table inet relais chargée"
	forward=$(sed -n '/chain forward {/,/}/p' <<<"$regles")
	if grep -q 'policy drop' <<<"$forward" && ! grep -q 'accept' <<<"$forward"; then
		ok "aucun transfert (forward en drop, sans accept)"
	else
		ko "chaîne forward : transfert possible"
	fi
	verifier "Wi‑Fi de gestion accepté" grep -q 'iifname "wlan0" accept' <<<"$regles"
	verifier "SSH accepté (tunnel, réseaux privés)" grep -q 'tcp dport 22 accept' <<<"$regles"
else
	ko "table inet relais absente"
fi

# --- SSH --------------------------------------------------------------------
verifier "sshd -t" sshd -t
if [[ -r /etc/ssh/sshd_config.d/50-relais.conf ]]; then
	verifier "tech arrive dans le menu (ForceCommand)" grep -qx 'forcecommand /usr/bin/relais-agent menu' \
		<<<"$(sshd -T -C user=tech,host=recette,addr=127.0.0.1 2>/dev/null)"
fi
nb=$(runuser -u relais -- env RELAIS_AGENT_STATE_DIR="$ETAT" relais-agent cles-ssh tech 2>/dev/null | grep -c . || true)
if [[ ${nb:-0} -gt 0 ]]; then ok "clés SSH reçues du hub : $nb"; else ko "relais-agent cles-ssh tech vide"; fi

# --- Wi‑Fi de gestion et page web -------------------------------------------
if grep -qx 'relais-wifi:wlan0' <<<"$(nmcli -t -f NAME,DEVICE connection show --active 2>/dev/null)"; then
	ok "point d'accès relais-wifi actif sur wlan0"
	code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 http://10.42.0.1/)
	if [[ $code == 200 ]]; then ok "page web sur http://10.42.0.1/"; else ko "page web sur 10.42.0.1 : HTTP $code"; fi
else
	ko "point d'accès relais-wifi inactif"
fi
ip4=$(ip -4 -o addr show dev "$ETH" 2>/dev/null | awk '{ sub("/.*", "", $4); print $4; exit }')
web_client=$(api reglages 2>/dev/null | jq -r '.web_reseau_client // empty' 2>/dev/null)
if [[ -z $ip4 ]]; then
	saute "HTTPS sur $ETH : pas d'adresse IPv4"
else
	code=$(curl -sk -o /dev/null -w '%{http_code}' --max-time 10 "https://$ip4/")
	case "$web_client:$code" in
	technicien:200 | technicien:303) ok "HTTPS sur $ETH ($ip4) : $code" ;;
	non:000) ok "HTTPS sur $ETH fermé (web_reseau_client = non)" ;;
	*) ko "HTTPS sur $ETH ($ip4) : HTTP $code, web_reseau_client = ${web_client:-?}" ;;
	esac
	code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "http://$ip4/")
	case "$web_client:$code" in
	technicien:30[18] | non:000) ok "HTTP sur $ETH : $code (jamais de page en clair)" ;;
	*) ko "HTTP sur $ETH : $code" ;;
	esac
fi

# --- État de l'agent ----------------------------------------------------------
if etat=$(api etat 2>/dev/null); then
	voisins=$(jq -r '[.reseau.voisins[]? | "\(.nom) (\(.protocole), \(.port))"] | join(", ")' <<<"$etat")
	if [[ -n $voisins ]]; then ok "voisins : $voisins"; else saute "voisins : aucun annoncé sur $ETH (switch sans CDP/LLDP ?)"; fi
	ports=$(jq -r '[.ports[]? | select(.adaptateur) | "\(.id) \(.vitesse)\(if .vitesse_auto then " auto" else "" end)"] | join(", ")' <<<"$etat")
	if [[ -n $ports ]]; then ok "ports console : $ports"; else saute "ports console : aucun adaptateur branché"; fi
else
	ko "API locale injoignable ($SOCKET)"
fi
if hub=$(api hub 2>/dev/null); then
	if jq -e '.EnLigne' <<<"$hub" >/dev/null; then
		ok "lien au hub : $(jq -r '"\(.Nom) (boîtier \(.BoitierID)), par \(.Chemin)"' <<<"$hub")"
	elif jq -e '.Provisionne' <<<"$hub" >/dev/null; then
		ko "lien au hub coupé ($(jq -r '.Cause' <<<"$hub"))"
	else
		ko "boîtier non appairé"
	fi
fi

# --- Profil à l'essai (modifie le réseau) -------------------------------------
if [[ -n $PROFIL_ESSAI ]]; then
	avant=$(api profils | jq -r '.[1].nom // ""')
	if ! api activer_profil "$(jq -nc --arg n "$PROFIL_ESSAI" '{Nom: $n}')" >/dev/null; then
		ko "activation de $PROFIL_ESSAI refusée"
	else
		debut=$(date +%s)
		etat_profil=
		while (($(date +%s) - debut < 120)); do
			etat_profil=$(api profils | jq -r '.[1] | "\(.etat) \(.nom)"')
			[[ $etat_profil == "retour "* || $etat_profil == "echec "* ]] && break
			sleep 3
		done
		duree=$(($(date +%s) - debut))
		if [[ $etat_profil == "retour $PROFIL_ESSAI" ]]; then
			ok "profil $PROFIL_ESSAI : retour en ${duree} s (précédent : ${avant:-aucun})"
		else
			ko "profil $PROFIL_ESSAI : « $etat_profil » après ${duree} s"
		fi
	fi
fi

printf '\n%d écart(s)\n' "$ECARTS"
exit $((ECARTS > 0))
