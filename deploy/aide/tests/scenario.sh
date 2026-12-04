#!/bin/sh
# Scénario de relais.sh contre le faux équipement monté par le test Go
# (internal/agent/aide, TestBibliothequeShell) : RELAIS_CONNEXION,
# RELAIS_ACCES_* et la socket de l'agent sont posés par le test. Chaque
# échec sort avec son propre code ; « scenario ok » à la fin.
set -u
. "$RELAIS_AIDE"

relais_connect acces || exit 10
relais_envoyer "show running-config" || exit 11
sortie=$(relais_attendre_invite) || exit 12
printf '%s\n' "$sortie" | grep -qx 'ligne 25' || exit 13
printf '%s\n' "$sortie" | grep -q 'More' && exit 14

relais_envoyer_secret "username x secret $RELAIS_ACCES_PASS" || exit 15
relais_attendre_invite '[>#] *$' 10 || exit 16

relais_attendre_invite 'rommon [0-9]+ >' 1 >/dev/null
[ $? -eq 1 ] || exit 17

[ "$(relais_ip_vers 127.0.0.1)" = 127.0.0.1 ] || exit 18

printf 'rapport\n' >rapport.md
relais_deposer rapport.md "Rapport final.md" || exit 19

relais_fin || exit 20
relais_envoyer "show version" 2>/dev/null
[ $? -eq 1 ] || exit 21
relais_envoyer 2>/dev/null
[ $? -eq 2 ] || exit 22
echo "scenario ok"
