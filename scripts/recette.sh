#!/usr/bin/env bash
# Acceptance test of an already deployed Relais hub, read-only: nothing is
# created, no session is opened.
#
#   scripts/recette.sh https://hub.exemple.fr
#
# RELAIS_RECETTE_ENTETE, optional, adds a header to each request
# ("Nom: valeur") to get through an authenticating proxy.
# The pages are requested in French (Accept-Language: fr), language of the
# checked texts, unless RELAIS_RECETTE_ENTETE sets Accept-Language.
# RELAIS_RECETTE_SSH, optional: host of the SSH jump, optional port
# (2222 by default), in the same form as RELAIS_SSH_HOST, such as
# ssh.relais.example.com:2522; failing that RELAIS_SSH_HOST, then the URL's
# host. "non" if RELAIS_SSH_LISTEN is empty.
# Exits with an error at the first discrepancy.
set -euo pipefail

if [[ $# -ne 1 ]]; then
	echo "usage : $0 <url du hub>" >&2
	exit 2
fi
base="${1%/}"

entete=()
if [[ -n "${RELAIS_RECETTE_ENTETE:-}" ]]; then
	entete=(-H "$RELAIS_RECETTE_ENTETE")
fi
if ! grep -qi '^accept-language:' <<<"${RELAIS_RECETTE_ENTETE:-}"; then
	entete+=(-H "Accept-Language: fr")
fi

# decouper_ssh writes "host port" for "host", "host:port",
# "IPv6 address" or "[IPv6 address]:port"; port 2222 by default.
decouper_ssh() {
	local v="$1" hote port=2222
	if [[ "$v" == \[* ]]; then
		hote="${v%%]*}"
		hote="${hote#[}"
		[[ "$v" == *]:* ]] && port="${v##*]:}"
	elif [[ "$v" == *:*:* ]]; then
		hote="$v"
	elif [[ "$v" == *:* ]]; then
		hote="${v%:*}"
		port="${v##*:}"
	else
		hote="$v"
	fi
	printf '%s %s\n' "$hote" "$port"
}

ok() { printf 'ok    %s\n' "$1"; }
ko() {
	printf 'ÉCART %s\n' "$1" >&2
	exit 1
}

# requete <method> <path> [curl options…]: prints the headers, an empty
# line, then the body. Does not follow redirects.
requete() {
	local methode="$1" chemin="$2"
	shift 2
	curl -sS --max-time 15 -X "$methode" -D - "${entete[@]}" "$@" "$base$chemin" 2>&1 || true
}

code_de() { sed -n '1s/^HTTP\/[0-9.]* \([0-9]*\).*/\1/p' <<<"$1"; }
corps_de() { sed '1,/^\r\{0,1\}$/d' <<<"$1"; }
entete_de() { grep -i "^$2:" <<<"$1" | head -n1 | cut -d: -f2- | tr -d '\r' | sed 's/^ *//' || true; }

attendre_code() {
	local quoi="$1" reponse="$2" attendu="$3" code
	code="$(code_de "$reponse")"
	[[ "$code" == "$attendu" ]] || ko "$quoi : code ${code:-aucun}, $attendu attendu"
}

# Health.
r="$(requete GET /health)"
attendre_code "GET /health" "$r" 200
[[ "$(corps_de "$r")" == ok ]] || ko "GET /health ne répond pas « ok »"
ok "santé"

# Installation done?
r="$(requete GET /setup)"
if [[ "$(code_de "$r")" == 200 ]]; then
	echo "ARRÊT installation non faite : /setup est ouverte, créer l'admin avec le jeton des logs" >&2
	exit 1
fi
attendre_code "GET /setup" "$r" 303
ok "installation faite"

# Login page.
r="$(requete GET /login)"
attendre_code "GET /login" "$r" 200
grep -q '<title>Connexion · Relais</title>' <<<"$r" || ko "GET /login : titre « Connexion · Relais » absent"
grep -q 'action="/login"' <<<"$r" || ko "GET /login : formulaire absent"
ok "page de connexion"

# Security headers.
csp="$(entete_de "$r" Content-Security-Policy)"
[[ "$csp" == *"default-src 'self'"* ]] || ko "Content-Security-Policy sans default-src 'self' : « $csp »"
[[ "$csp" == *"frame-ancestors 'none'"* ]] || ko "Content-Security-Policy sans frame-ancestors 'none' : « $csp »"
[[ "$(entete_de "$r" X-Content-Type-Options)" == nosniff ]] || ko "X-Content-Type-Options: nosniff absent"
ok "en-têtes de sécurité"

# Anonymous sent to the login.
r="$(requete GET /devices)"
attendre_code "GET /devices sans session" "$r" 303
[[ "$(entete_de "$r" Location)" == /login ]] || ko "GET /devices sans session : renvoi vers « $(entete_de "$r" Location) »"
ok "anonyme renvoyé vers /login"

# Static files served, folders never listed.
attendre_code "GET /static/relais.css" "$(requete GET /static/relais.css)" 200
for d in /static/ /static/js/ /static/fonts/ /static/vendor/ /static/vendor/xterm/; do
	attendre_code "GET $d" "$(requete GET "$d")" 404
done
ok "/static/ ne liste aucun dossier"

# Pairing: an invalid code is refused.
r="$(requete POST /api/v1/pairing -H 'Content-Type: application/json' \
	--data '{"code":"RECETTE-CODE-INVALIDE","nom_hote":"recette","version_agent":"recette","arch":"amd64"}')"
attendre_code "POST /api/v1/pairing (code invalide)" "$r" 403
grep -q '"erreur":"code refusé"' <<<"$r" || ko "POST /api/v1/pairing : réponse inattendue"
ok "appairage refuse un code invalide"

# Boxes' gateway: without a token, refusal.
attendre_code "GET /agent/v1 sans jeton" "$(requete GET /agent/v1)" 401
ok "/agent/v1 refuse sans jeton"

# Milestone 5: pages served (redirect to the login without a session),
# boxes' scripts refused without a token.
for p in /settings/signing /settings/agent /executions /credentials; do
	r="$(requete GET "$p")"
	attendre_code "GET $p sans session" "$r" 303
	[[ "$(entete_de "$r" Location)" == /login ]] || ko "GET $p sans session : renvoi vers « $(entete_de "$r" Location) »"
done
ok "pages des scripts et de l'agent servies"
attendre_code "GET /agent/v1/scripts sans jeton" "$(requete GET /agent/v1/scripts/x/y)" 401
ok "/agent/v1/scripts refuse sans jeton"

# Milestone 6: devices, configurations, prepared operations (redirect to
# the login without a session).
for p in /equipment /configs /operations /operations/new; do
	r="$(requete GET "$p")"
	attendre_code "GET $p sans session" "$r" 303
	[[ "$(entete_de "$r" Location)" == /login ]] || ko "GET $p sans session : renvoi vers « $(entete_de "$r" Location) »"
done
ok "pages des équipements, configurations et opérations servies"

# SSH jump: banner and host key, without an authentication attempt.
ssh_cible="${RELAIS_RECETTE_SSH:-${RELAIS_SSH_HOST:-}}"
if [[ -z "$ssh_cible" ]]; then
	hote="${base#*://}"
	hote="${hote%%/*}"
	hote="${hote##*@}"
	if [[ "$hote" == \[* ]]; then
		hote="${hote%%]*}]"
	else
		hote="${hote%%:*}"
	fi
	ssh_cible="$hote:2222"
fi
if [[ "$ssh_cible" == non ]]; then
	ok "rebond SSH non vérifié (RELAIS_RECETTE_SSH=non)"
else
	read -r ssh_hote ssh_port <<<"$(decouper_ssh "$ssh_cible")"
	command -v ssh-keyscan >/dev/null || ko "ssh-keyscan absent (paquet openssh-client)"
	r="$(ssh-keyscan -T 10 -t ed25519 -p "$ssh_port" "$ssh_hote" 2>&1 || true)"
	grep -q 'SSH-2.0-Relais' <<<"$r" || ko "rebond SSH $ssh_cible : bannière SSH-2.0-Relais absente : « $(head -n1 <<<"${r:-rien reçu}") »"
	grep -q ' ssh-ed25519 ' <<<"$r" || ko "rebond SSH $ssh_cible : pas de clé d'hôte ed25519"
	ok "rebond SSH $ssh_cible : $(grep ' ssh-ed25519 ' <<<"$r" | head -n1 | cut -d' ' -f2-3 | cut -c1-40)…"
fi

echo "recette OK : $base"
