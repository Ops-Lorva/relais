package agentproto

import "net/http"

// ErreurRevoque est le champ "erreur" du refus fait à un boîtier révoqué.
const ErreurRevoque = "revoque"

// RefuserRevoque répond au boîtier révoqué qui présente son jeton : 401
// avec {"erreur":"revoque"}, seul refus sur lequel l'agent se
// déprovisionne. Même réponse pour la passerelle, files/{id} et sessions.
func RefuserRevoque(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte(`{"erreur":"` + ErreurRevoque + `"}` + "\n"))
}
