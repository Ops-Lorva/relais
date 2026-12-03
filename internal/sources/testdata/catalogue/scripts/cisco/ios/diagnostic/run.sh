#!/bin/sh
set -eu
relais_connect acces
echo "@etape 1 ok"
relais_envoyer "show version"
echo "@etape 2 ok"
