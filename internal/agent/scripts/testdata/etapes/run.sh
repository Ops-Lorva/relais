#!/bin/sh
# Script du banc du moteur : étapes, sortie, erreur, environnement.
if [ "$1" = "--lister" ]; then
	echo '"10"'
	echo '{"valeur": "20", "libelle": "VLAN 20"}'
	exit 0
fi
echo "@etape 1"
echo "cible=$RELAIS_PARAM_CIBLE"
echo "@etape 1 ok lu"
echo "@etape 2 ko $RELAIS_ACCES_PASS"
echo "erreur intermédiaire" >&2
echo "dernière erreur" >&2
echo "@etape 3 ok"
exit 3
