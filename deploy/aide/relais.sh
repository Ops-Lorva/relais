# Helper library for Relais scripts, in shell (docs/en/scripts.md):
#
#	. "$RELAIS_AIDE"
#
# Each function calls « relais-agent aide <command> », which reaches
# the agent through $RELAIS_SOCKET with $RELAIS_JETON; the agent holds the session
# to the device ($RELAIS_CONNEXION). Exit codes: 0 success;
# 1 expected failure (timeout, credential refused, connection
# impossible), message on standard error; 2 usage; 3 token refused
# or run finished.
#
# A secret never goes as a command argument nor into a file:
# relais_envoyer_secret hands it to relais-agent on its standard input
# (printf is a shell builtin), and the RELAIS_<ID>_* credentials are read
# by relais-agent from the environment.

# relais_connect [ID]: opens the session to $RELAIS_CONNEXION; with ID,
# authenticates with RELAIS_<ID>_* (console: relais_console_login).
relais_connect() {
	relais-agent aide connect "$@"
}

# relais_envoyer LINE: sends a line (carriage return added).
relais_envoyer() {
	relais-agent aide envoyer "$@"
}

# relais_envoyer_secret LINE: sends a line that contains a secret,
# never as an argument nor in the output; its echo is masked.
relais_envoyer_secret() {
	if [ $# -ne 1 ]; then
		echo "relais_envoyer_secret LIGNE" >&2
		return 2
	fi
	printf '%s\n' "$1" | relais-agent aide envoyer-secret
}

# relais_attendre_invite [PATTERN] [TIMEOUT]: writes what the device
# sent up to the prompt (ERE, default « [>#] *$ », --More-- paged by itself);
# exit code 1 on timeout (60 s by default).
relais_attendre_invite() {
	relais-agent aide attendre-invite "$@"
}

# relais_console_login [ID]: Username:, Password:, >, enable with
# RELAIS_<ID>_* (ID: acces by default).
relais_console_login() {
	relais-agent aide console-login "$@"
}

# relais_break: serial break (console only).
relais_break() {
	relais-agent aide break "$@"
}

# relais_ip_vers ADDRESS: writes the box address on the device side
# (for TFTP or HTTP).
relais_ip_vers() {
	relais-agent aide ip-vers "$@"
}

# relais_deposer [--type running|startup|autre] FILE [NAME]: sends a
# file from the run folder to the hub (64 MiB at most), filed according to
# $RELAIS_DESTINATION; --type makes it a device configuration.
relais_deposer() {
	relais-agent aide deposer "$@"
}

# relais_fin: closes the session (otherwise closed at the end of the run).
relais_fin() {
	relais-agent aide fin "$@"
}
