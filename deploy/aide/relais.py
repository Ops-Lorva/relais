"""Bibliothèque d'aide des scripts Relais, en Python (docs/en/scripts.md).

    import relais
    relais.connect("acces")
    relais.envoyer("show version")
    print(relais.attendre_invite())

Chaque fonction appelle « relais-agent aide <commande> », qui joint l'agent
par $RELAIS_SOCKET avec $RELAIS_JETON ; l'agent tient la session vers
l'équipement ($RELAIS_CONNEXION). Un code de retour non nul lève
relais.Erreur (attribut code : 1 échec attendu, 2 usage, 3 jeton refusé ou
exécution finie ; attribut sortie : ce qui a été lu avant l'échec). Les
messages de relais-agent sont recopiés sur la sortie d'erreur.

Un secret ne passe jamais en argument d'une commande ni dans un fichier :
envoyer_secret le donne à relais-agent sur son entrée standard, et les
identifiants RELAIS_<ID>_* sont lus par relais-agent dans l'environnement.
"""

import subprocess
import sys

__all__ = [
    "Erreur", "connect", "envoyer", "envoyer_secret", "attendre_invite",
    "console_login", "break_", "ip_vers", "deposer", "fin",
]


class Erreur(Exception):
    """Échec de « relais-agent aide » : code de retour, message, sortie."""

    def __init__(self, code, message, sortie=""):
        super().__init__(message or "relais-agent aide : code %d" % code)
        self.code = code
        self.sortie = sortie


def _aide(*args, entree=None):
    p = subprocess.run(
        ["relais-agent", "aide"] + [str(a) for a in args],
        input=entree,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    sortie = p.stdout.decode("utf-8", "replace")
    message = p.stderr.decode("utf-8", "replace")
    if message:
        sys.stderr.write(message)
        sys.stderr.flush()
    if p.returncode != 0:
        raise Erreur(p.returncode, message.strip(), sortie)
    return sortie


def connect(id=None):
    """Ouvre la session vers RELAIS_CONNEXION ; avec id, s'authentifie
    avec RELAIS_<ID>_* (console : console_login)."""
    if id is None:
        _aide("connect")
    else:
        _aide("connect", id)


def envoyer(ligne):
    """Envoie une ligne (retour chariot ajouté)."""
    _aide("envoyer", ligne)


def envoyer_secret(ligne):
    """Envoie une ligne qui contient un secret, jamais en argument ni dans
    la sortie ; son écho est masqué."""
    _aide("envoyer-secret", entree=(ligne + "\n").encode("utf-8"))


def attendre_invite(motif=None, delai=60):
    """Rend ce que l'équipement a envoyé jusqu'à l'invite (ERE, défaut
    « [>#] *$ », --More-- paginé seul) ; Erreur (code 1) au délai
    dépassé."""
    return _aide("attendre-invite", motif or "", int(delai))


def console_login(id="acces"):
    """Username:, Password:, >, enable avec RELAIS_<ID>_*."""
    _aide("console-login", id)


def break_():
    """Break série (console seulement)."""
    _aide("break")


def ip_vers(adresse):
    """Rend l'adresse du boîtier côté de l'équipement (TFTP, HTTP)."""
    return _aide("ip-vers", adresse).strip()


def deposer(chemin, nom=None, type=None):
    """Envoie un fichier du dossier de l'exécution au hub (64 Mio au plus),
    rangé selon RELAIS_DESTINATION ; type (running, startup, autre) en
    fait une configuration de l'équipement."""
    args = ["deposer"]
    if type is not None:
        args += ["--type", type]
    args.append(chemin)
    if nom is not None:
        args.append(nom)
    _aide(*args)


def fin():
    """Ferme la session (sinon fermée à la fin de l'exécution)."""
    _aide("fin")
