package outils

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// tailleMaxDepot bounds a drop's body; replaced by the tests.
var tailleMaxDepot int64 = agentproto.TailleMaxCapture

// dossierCaptures files the encrypted captures under <Donnees>, one
// subfolder per box; they go into the backups like the console
// recordings. The drops in progress (.depot-*) are hidden, hence outside
// the backups.
const dossierCaptures = "captures"

var errTropGros = errors.New("capture trop grosse")

// avantEnregistrer is called between the "already kept" check and the
// insertion; replaced by the tests to slip a concurrent drop in there.
var avantEnregistrer = func() {}

// HandlerCaptures serves POST /agent/v1/captures?outil=<id>: the box,
// authenticated by its token, drops a tool's capture (pcapng body,
// agentproto.TailleMaxCapture at most, hash in agentproto.EnteteSHA256).
// 201 kept, or already received with the same hash; 400 hash missing or
// wrong (nothing is kept); 404 tool unknown to this box; 409 another
// capture is already kept for this tool; 413 too big; 401 token refused.
func HandlerCaptures(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		boitierID, nom, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
			return
		}
		outil := r.URL.Query().Get("outil")
		var lance int64
		err := d.DB.QueryRowContext(ctx, `SELECT lance_le FROM outils_executions WHERE id = ? AND boitier_id = ? AND type = 'capture'`,
			outil, boitierID).Scan(&lance)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "outil inconnu", http.StatusNotFound)
			return
		}
		if err != nil {
			erreurDepot(w, err)
			return
		}
		attendue, err := hex.DecodeString(r.Header.Get(agentproto.EnteteSHA256))
		if err != nil || len(attendue) != sha256.Size {
			http.Error(w, "empreinte absente ou mal formée", http.StatusBadRequest)
			return
		}
		sha := hex.EncodeToString(attendue)
		var deja string
		err = d.DB.QueryRowContext(ctx, `SELECT sha256 FROM captures WHERE outil_id = ? AND boitier_id = ? LIMIT 1`, outil, boitierID).Scan(&deja)
		switch {
		case err == nil && deja == sha:
			w.WriteHeader(http.StatusCreated)
			return
		case err == nil:
			http.Error(w, "autre capture déjà gardée", http.StatusConflict)
			return
		case !errors.Is(err, sql.ErrNoRows):
			erreurDepot(w, err)
			return
		}
		if r.ContentLength > tailleMaxDepot {
			http.Error(w, "capture trop grosse", http.StatusRequestEntityTooLarge)
			return
		}
		temp, taille, somme, err := ecrireTemporaire(d, boitierID, r.Body)
		if err != nil {
			if errors.Is(err, errTropGros) {
				http.Error(w, "capture trop grosse", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "corps illisible", http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare(somme, attendue) != 1 {
			mettreDeCote(d, temp)
			http.Error(w, "empreinte fausse", http.StatusBadRequest)
			return
		}
		avantEnregistrer()
		nomFichier := nom + "-" + time.Unix(lance, 0).In(reglages.Fuseau(ctx, d)).Format("20060102T150405") + "-" + outil + ".pcapng"
		if err := enregistrer(ctx, d, boitierID, outil, nomFichier, taille, sha, temp); err != nil {
			mettreDeCote(d, temp)
			if estDoublon(err) {
				// A concurrent drop of the same execution got in first.
				http.Error(w, "autre capture déjà gardée", http.StatusConflict)
				return
			}
			erreurDepot(w, err)
			return
		}
		log.Printf("outils: capture de %s déposée par le boîtier %d (%d octets)", outil, boitierID, taille)
		w.WriteHeader(http.StatusCreated)
	})
}

// ecrireTemporaire encrypts the body into a hidden file of the box's
// captures folder; returns its path relative to Donnees, its plaintext
// size and its SHA-256 sum.
func ecrireTemporaire(d *app.Deps, boitierID int64, src io.Reader) (string, int64, []byte, error) {
	dossier := dossierCaptures + "/" + strconv.FormatInt(boitierID, 10)
	if err := os.MkdirAll(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossier)), 0o700); err != nil {
		return "", 0, nil, err
	}
	var hasard [8]byte
	rand.Read(hasard[:])
	chemin := dossier + "/.depot-" + hex.EncodeToString(hasard[:])
	f, err := os.OpenFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, nil, err
	}
	h := sha256.New()
	var n int64
	cw, err := d.Cles.Ecrivain(f)
	if err == nil {
		n, err = io.Copy(io.MultiWriter(cw, h), io.LimitReader(src, tailleMaxDepot+1))
		if err == nil && n > tailleMaxDepot {
			err = errTropGros
		}
		if errc := cw.Close(); err == nil {
			err = errc
		}
	}
	if errc := f.Close(); err == nil {
		err = errc
	}
	if err != nil {
		mettreDeCote(d, chemin)
		return "", 0, nil, err
	}
	return chemin, n, h.Sum(nil), nil
}

// mettreDeCote renames a refused or unfinished drop (path relative to
// Donnees) to .echec: never deleted, always hidden.
func mettreDeCote(d *app.Deps, chemin string) {
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(complet, complet+".echec"); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("outils: %s : %v", chemin, err)
	}
}

// enregistrer adds the captures row and places the encrypted file under
// its ID.
func enregistrer(ctx context.Context, d *app.Deps, boitierID int64, outil, nom string, taille int64, sha, temp string) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO captures (outil_id, boitier_id, nom, taille, sha256, recue_le) VALUES (?, ?, ?, ?, ?, ?)`,
		outil, boitierID, nom, taille, sha, time.Now().Unix())
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	chemin := dossierCaptures + "/" + strconv.FormatInt(boitierID, 10) + "/" + strconv.FormatInt(id, 10) + ".pcapng.rlv"
	if _, err := tx.ExecContext(ctx, `UPDATE captures SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)))
		return err
	}
	return nil
}

// estDoublon says whether err comes from the unique index
// captures(outil_id, boitier_id).
func estDoublon(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func erreurDepot(w http.ResponseWriter, err error) {
	log.Printf("outils: dépôt : %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}

// telecharger serves GET /devices/{id}/tools/runs/{run}/capture, under
// elevation: the decrypted capture, as an attachment; logged.
func (h *hub) telecharger(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	e, ok, err := lireExecution(ctx, h.d, b.ID, r.PathValue("run"))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok || e.Capture == nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "tools.error.not_found"))
		return
	}
	f, err := os.Open(filepath.Join(h.d.Cfg.Donnees, filepath.FromSlash(e.Capture.chemin)))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer f.Close()
	src, err := h.d.Cles.Lecteur(f)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &b.ID, "tools.audit.capture_downloaded", e.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": e.Capture.Nom}))
	w.Header().Set("Content-Length", strconv.FormatInt(e.Capture.Taille, 10))
	if _, err := io.Copy(w, src); err != nil {
		// Headers sent: the response stops there.
		log.Printf("outils: lecture de la capture de %s : %v", e.ID, err)
	}
}
