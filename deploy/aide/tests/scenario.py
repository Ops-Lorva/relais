"""Scénario de relais.py contre le faux équipement monté par le test Go
(internal/agent/aide, TestBibliothequePython) : RELAIS_CONNEXION,
RELAIS_ACCES_* et la socket de l'agent sont posés par le test. Chaque échec
sort avec son propre code ; « scenario ok » à la fin."""

import os
import sys

import relais


def echec(code, message):
    print(message, file=sys.stderr)
    sys.exit(code)


relais.connect("acces")
relais.envoyer("show running-config")
sortie = relais.attendre_invite()
if "ligne 25" not in sortie.splitlines() or "More" in sortie:
    echec(13, sortie)

relais.envoyer_secret("username x secret " + os.environ["RELAIS_ACCES_PASS"])
print(relais.attendre_invite(r"[>#] *$", 10), end="")

try:
    relais.attendre_invite(r"rommon [0-9]+ >", 1)
    echec(17, "délai non signalé")
except relais.Erreur as e:
    if e.code != 1:
        echec(17, "code %d" % e.code)

if relais.ip_vers("127.0.0.1") != "127.0.0.1":
    echec(18, "ip_vers")

with open("rapport.md", "w") as f:
    f.write("rapport\n")
relais.deposer("rapport.md", "Rapport final.md")

relais.fin()
try:
    relais.envoyer("show version")
    echec(21, "envoyer sans session")
except relais.Erreur as e:
    if e.code != 1:
        echec(21, "code %d" % e.code)
print("scenario ok")
