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

// BoitierDuJeton authentifie le boîtier d'une requête HTTP d'agent par son
// jeton (Authorization: Bearer) et rend son identifiant et son nom. Un
// refus est déjà écrit : 401 pour un jeton absent ou inconnu, 401
// agentproto.ErreurRevoque pour un boîtier révoqué, 401 et journal pour
// une requête arrivée par le tunnel d'une autre adresse que celle du
// boîtier (même règle que la connexion des agents) ; 500 sur erreur de
// base.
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
	// Par le tunnel, RemoteAddr est l'adresse de tunnel du pair, qui doit
	// être celle du boîtier du jeton.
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
