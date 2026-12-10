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
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Handler serves GET /agent/v1/files/{id} to the boxes, authenticated by
// their agent token: the file decrypted as a stream, if there is a
// pending preparation for this box and this file; otherwise 404. A
// "bytes=N-" range (resume) returns 206.
func Handler(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		boitierID, _, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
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
		// Block encryption cannot seek: the beginning is decrypted and discarded,
		// as a stream.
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
			// The headers are gone: the cut is enough to signal the failure.
			log.Printf("transferts: envoi du fichier %d au boîtier %d : %v", fichierID, boitierID, err)
		}
	})
}

// plage reads a "bytes=N-" or "bytes=N-M" Range header and returns N (the
// end is ignored: the box always resumes to the end). Without a header,
// or with an unsupported form, 0: the whole file. ok is false if N is
// beyond the file.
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

func erreurInterne(w http.ResponseWriter, err error) {
	log.Printf("transferts: %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}
