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
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// tailleMaxDepot borne le corps d'un dépôt ; remplacée par les tests.
var tailleMaxDepot int64 = agentproto.TailleMaxCapture

// dossierCaptures range les captures chiffrées sous <Donnees>, une
// sous-dossier par boîtier ; elles partent dans les sauvegardes comme les
// enregistrements de console. Les dépôts en cours (.depot-*) sont cachés,
// donc hors des sauvegardes.
const dossierCaptures = "captures"

var errTropGros = errors.New("capture trop grosse")

// HandlerCaptures sert POST /agent/v1/captures?outil=<id> : le boîtier,
// authentifié par son jeton, dépose la capture d'un outil (corps pcapng,
// agentproto.TailleMaxCapture au plus, empreinte dans
// agentproto.EnteteSHA256). 201 gardée, ou déjà reçue avec la même
// empreinte ; 400 empreinte absente ou fausse (rien n'est gardé) ; 404
// outil inconnu de ce boîtier ; 409 une autre capture est déjà gardée pour
// cet outil ; 413 trop grosse ; 401 jeton refusé.
func HandlerCaptures(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		boitierID, nom, ok := boitierDuJeton(w, r, d)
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
		nomFichier := nom + "-" + time.Unix(lance, 0).UTC().Format("20060102T150405Z") + "-" + outil + ".pcapng"
		if err := enregistrer(ctx, d, boitierID, outil, nomFichier, taille, sha, temp); err != nil {
			mettreDeCote(d, temp)
			erreurDepot(w, err)
			return
		}
		log.Printf("outils: capture de %s déposée par le boîtier %d (%d octets)", outil, boitierID, taille)
		w.WriteHeader(http.StatusCreated)
	})
}

// ecrireTemporaire chiffre le corps dans un fichier caché du dossier des
// captures du boîtier ; rend son chemin relatif à Donnees, sa taille en
// clair et sa somme SHA-256.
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

// mettreDeCote renomme un dépôt refusé ou inachevé (chemin relatif à
// Donnees) en .echec : jamais supprimé, toujours caché.
func mettreDeCote(d *app.Deps, chemin string) {
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(complet, complet+".echec"); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("outils: %s : %v", chemin, err)
	}
}

// enregistrer ajoute la ligne captures et place le fichier chiffré sous
// son ID.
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

// boitierDuJeton authentifie le boîtier par son jeton d'agent, avec la
// même règle de source par le tunnel que la connexion des agents (comme
// le dépôt des sessions).
func boitierDuJeton(w http.ResponseWriter, r *http.Request, d *app.Deps) (int64, string, bool) {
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
		erreurDepot(w, err)
		return 0, "", false
	}
	if revoque {
		agentproto.RefuserRevoque(w)
		return 0, "", false
	}
	if adresse, admise := tunnel.SourceAdmise(ctx, r.RemoteAddr, ip, cible); !admise {
		if err := journal.Ecrire(ctx, d.DB, nil, nom, &boitierID, "gateway.audit.tunnel_source_refused", adresse.String()); err != nil {
			log.Printf("outils: journal : %v", err)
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

func erreurDepot(w http.ResponseWriter, err error) {
	log.Printf("outils: dépôt : %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}

// telecharger sert GET /devices/{id}/tools/runs/{run}/capture : la capture
// déchiffrée, en pièce jointe ; journalisé.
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
		// En-têtes partis : la réponse s'arrête là.
		log.Printf("outils: lecture de la capture de %s : %v", e.ID, err)
	}
}
