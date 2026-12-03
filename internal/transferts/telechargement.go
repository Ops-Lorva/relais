package transferts

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Handler sert GET /agent/v1/files/{id} aux boîtiers, authentifiés par
// leur jeton d'agent : le fichier déchiffré en flux, s'il existe une
// préparation en cours pour ce boîtier et ce fichier ; sinon 404. Une
// plage « bytes=N- » (reprise) rend 206.
func Handler(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		jeton, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || jeton == "" || len(jeton) > 256 {
			refuserJeton(w)
			return
		}
		var boitierID int64
		var nom, ip, cible string
		var revoque bool
		err := d.DB.QueryRowContext(ctx, `SELECT id, nom, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, ''), revoque_le IS NOT NULL FROM boitiers WHERE jeton_hash = ?`,
			store.HashJeton(jeton)).Scan(&boitierID, &nom, &ip, &cible, &revoque)
		if errors.Is(err, sql.ErrNoRows) {
			refuserJeton(w)
			return
		}
		if err != nil {
			erreurInterne(w, err)
			return
		}
		if revoque {
			refuserRevoque(w)
			return
		}
		// Même règle que la connexion des agents : par le tunnel, RemoteAddr
		// est l'adresse de tunnel du pair, qui doit être celle du boîtier du
		// jeton.
		if adresse, admise := tunnel.SourceAdmise(ctx, r.RemoteAddr, ip, cible); !admise {
			if err := journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "gateway.audit.tunnel_source_refused", adresse.String()); err != nil {
				log.Printf("transferts: journal : %v", err)
			}
			refuserJeton(w)
			return
		}
		fichierID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || fichierID <= 0 {
			http.NotFound(w, r)
			return
		}
		var transfert int64
		err = d.DB.QueryRowContext(ctx, `SELECT id FROM transferts WHERE boitier_id = ? AND fichier_id = ? AND annule_le IS NULL AND jusqua > ?
			ORDER BY id DESC LIMIT 1`, boitierID, fichierID, time.Now().Unix()).Scan(&transfert)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			erreurInterne(w, err)
			return
		}
		f, err := lireFichier(ctx, d.DB, fichierID)
		if errors.Is(err, ErrIntrouvable) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			erreurInterne(w, err)
			return
		}
		debut, ok := plage(r.Header.Get("Range"), f.taille)
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", f.taille))
			http.Error(w, "plage hors du fichier", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		src, err := os.Open(filepath.Join(d.Cfg.Donnees, f.chemin))
		if err != nil {
			erreurInterne(w, err)
			return
		}
		defer src.Close()
		clair, err := d.Cles.Lecteur(src)
		if err != nil {
			erreurInterne(w, err)
			return
		}
		// Le chiffrement par blocs ne se positionne pas : le début est
		// déchiffré et jeté, en flux.
		if debut > 0 {
			if _, err := io.CopyN(io.Discard, clair, debut); err != nil {
				erreurInterne(w, err)
				return
			}
		}
		if _, err := d.DB.ExecContext(ctx, `UPDATE transferts SET telecharge_le = ? WHERE id = ?`, time.Now().Unix(), transfert); err != nil {
			log.Printf("transferts: %d : %v", transfert, err)
		}
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Length", strconv.FormatInt(f.taille-debut, 10))
		h.Set("X-Relais-SHA512", f.sha512)
		h.Set("X-Relais-MD5", f.md5)
		h.Set("Accept-Ranges", "bytes")
		if debut > 0 {
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", debut, f.taille-1, f.taille))
			w.WriteHeader(http.StatusPartialContent)
		}
		if _, err := io.Copy(w, clair); err != nil {
			// Les en-têtes sont partis : la coupure suffit à signaler l'échec.
			log.Printf("transferts: envoi du fichier %d au boîtier %d : %v", fichierID, boitierID, err)
		}
	})
}

// plage lit un en-tête Range « bytes=N- » ou « bytes=N-M » et rend N (la
// fin est ignorée : le boîtier reprend toujours jusqu'au bout). Sans
// en-tête, ou avec une forme non prise en charge, 0 : tout le fichier.
// ok est faux si N est au-delà du fichier.
func plage(entete string, taille int64) (debut int64, ok bool) {
	spec, trouve := strings.CutPrefix(entete, "bytes=")
	if !trouve || strings.Contains(spec, ",") {
		return 0, true
	}
	n, _, trouve := strings.Cut(spec, "-")
	if !trouve || n == "" {
		return 0, true
	}
	debut, err := strconv.ParseInt(n, 10, 64)
	if err != nil || debut < 0 {
		return 0, true
	}
	if debut >= taille && !(debut == 0 && taille == 0) {
		return 0, false
	}
	return debut, true
}

func refuserJeton(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "jeton refusé", http.StatusUnauthorized)
}

// refuserRevoque : même réponse que la passerelle au boîtier révoqué,
// 401 avec {"erreur":"revoque"}.
func refuserRevoque(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	w.Write([]byte(`{"erreur":"revoque"}` + "\n"))
}

func erreurInterne(w http.ResponseWriter, err error) {
	log.Printf("transferts: %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}
