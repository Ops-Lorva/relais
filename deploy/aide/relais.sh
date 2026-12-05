# Bibliothèque d'aide des scripts Relais, en shell (docs/en/scripts.md) :
#
#	. "$RELAIS_AIDE"
#
# Chaque fonction appelle « relais-agent aide <commande> », qui joint
# l'agent par $RELAIS_SOCKET avec $RELAIS_JETON ; l'agent tient la session
# vers l'équipement ($RELAIS_CONNEXION). Codes de retour : 0 succès ;
# 1 échec attendu (délai dépassé, identifiant refusé, connexion
# impossible), message sur la sortie d'erreur ; 2 usage ; 3 jeton refusé
# ou exécution finie.
#
# Un secret ne passe jamais en argument d'une commande ni dans un fichier :
# relais_envoyer_secret le donne à relais-agent sur son entrée standard
# (printf est interne au shell), et les identifiants RELAIS_<ID>_* sont lus
# par relais-agent dans l'environnement.

# relais_connect [ID] : ouvre la session vers $RELAIS_CONNEXION ; avec ID,
# s'authentifie avec RELAIS_<ID>_* (console : relais_console_login).
relais_connect() {
	relais-agent aide connect "$@"
}

# relais_envoyer LIGNE : envoie une ligne (retour chariot ajouté).
relais_envoyer() {
	relais-agent aide envoyer "$@"
}

# relais_envoyer_secret LIGNE : envoie une ligne qui contient un secret,
# jamais en argument ni dans la sortie ; son écho est masqué.
relais_envoyer_secret() {
	if [ $# -ne 1 ]; then
		echo "relais_envoyer_secret LIGNE" >&2
		return 2
	fi
	printf '%s\n' "$1" | relais-agent aide envoyer-secret
}

# relais_attendre_invite [MOTIF] [DÉLAI] : écrit ce que l'équipement a
# envoyé jusqu'à l'invite (ERE, défaut « [>#] *$ », --More-- paginé seul) ;
# code 1 au délai dépassé (60 s par défaut).
relais_attendre_invite() {
	relais-agent aide attendre-invite "$@"
}

# relais_console_login [ID] : Username:, Password:, >, enable avec
# RELAIS_<ID>_* (ID : acces par défaut).
relais_console_login() {
	relais-agent aide console-login "$@"
}

# relais_break : break série (console seulement).
relais_break() {
	relais-agent aide break "$@"
}

# relais_ip_vers ADRESSE : écrit l'adresse du boîtier côté de l'équipement
# (pour TFTP ou HTTP).
relais_ip_vers() {
	relais-agent aide ip-vers "$@"
}

# relais_deposer [--type running|startup|autre] FICHIER [NOM] : envoie un
# fichier du dossier de l'exécution au hub (64 Mio au plus), rangé selon
# $RELAIS_DESTINATION ; --type en fait une configuration de l'équipement.
relais_deposer() {
	relais-agent aide deposer "$@"
}

# relais_fin : ferme la session (sinon fermée à la fin de l'exécution).
relais_fin() {
	relais-agent aide fin "$@"
}
