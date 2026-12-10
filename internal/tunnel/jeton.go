package tunnel

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

// BoitierDuJeton authenticates the box of an agent HTTP request by its
// token (Authorization: Bearer) and returns its identifier and its name.
// A refusal is already written: 401 for a missing or unknown token, 401
// agentproto.ErreurRevoque for a revoked box, 401 and log for a request
// that arrived through the tunnel from an address other than the box's
// (same rule as the agents' connection); 500 on a database error.
func BoitierDuJeton(w http.ResponseWriter, r *http.Request, d *app.Deps) (int64, string, bool) {
	ctx := r.Context()
	jeton, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || jeton == "" || len(jeton) > 256 {
		refuserJeton(w)
		return 0, "", false
	}
	var boitierID int64
	var nom, ip, cible string
	var revoque bool
	err := d.DB.QueryRowContext(ctx, `SELECT id, nom, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, ''), revoque_le IS NOT NULL FROM boitiers WHERE jeton_hash = ?`,
		store.HashJeton(jeton)).Scan(&boitierID, &nom, &ip, &cible, &revoque)
	if errors.Is(err, sql.ErrNoRows) {
		refuserJeton(w)
		return 0, "", false
	}
	if err != nil {
		log.Printf("tunnel: jeton d'agent (%s) : %v", r.URL.Path, err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return 0, "", false
	}
	if revoque {
		agentproto.RefuserRevoque(w)
		return 0, "", false
	}
	// Through the tunnel, RemoteAddr is the peer's tunnel address, which must
	// be that of the token's box.
	if adresse, admise := SourceAdmise(ctx, r.RemoteAddr, ip, cible); !admise {
		if err := journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "gateway.audit.tunnel_source_refused", adresse.String()); err != nil {
			log.Printf("tunnel: journal : %v", err)
		}
		refuserJeton(w)
		return 0, "", false
	}
	return boitierID, nom, true
}

func refuserJeton(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "jeton refusé", http.StatusUnauthorized)
}
