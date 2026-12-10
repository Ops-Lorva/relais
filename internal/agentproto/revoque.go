package agentproto

import "net/http"

// ErreurRevoque is the "erreur" field of the refusal given to a revoked box.
const ErreurRevoque = "revoque"

// RefuserRevoque answers the revoked box that presents its token: 401
// with {"erreur":"revoque"}, the only refusal on which the agent
// deprovisions itself. Same response for the gateway, files/{id} and
// sessions.
func RefuserRevoque(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte(`{"erreur":"` + ErreurRevoque + `"}` + "\n"))
}
