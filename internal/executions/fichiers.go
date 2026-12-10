package executions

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
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/configs"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// tailleMaxDepot bounds a drop's body; replaced by the tests.
var tailleMaxDepot int64 = agentproto.TailleMaxDepot

var errTropGros = errors.New("dépôt trop gros")

// Filing errors (erreur_rangement column): translation keys.
const (
	rangementRefuse = "executions.files.refused"
	rangementEchec  = "executions.files.failed"
)

// HandlerDepots serves POST /agent/v1/depots: the box, authenticated by
// its token, drops a file produced by an execution (headers
// agentproto.EnteteExecution, EnteteNom, EnteteDestination, EnteteSHA256;
// agentproto.TailleMaxDepot at most). The file is kept encrypted,
// attached to the execution, then a copy is filed in the library
// according to the destination, with the rights of whoever launched
// (local execution: site or bibliotheque only); a running or startup
// typed drop is never copied there: configs.Deposer files it in the
// site's sensitive Configurations folder. 201 kept, or already received
// with the same hash; 400 header missing or malformed, wrong hash; 401
// token refused; 404 execution of another box, or unknown hub execution;
// 409 another file with the same name is already kept; 413 too big. A
// local execution still unknown (execution.locale not yet received) is
// accepted, and filed when it arrives.
func HandlerDepots(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		boitierID, nomBoitier, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
			return
		}
		exec := r.Header.Get(agentproto.EnteteExecution)
		if !agentproto.IDExecutionValide(exec) {
			http.Error(w, "exécution absente ou mal formée", http.StatusBadRequest)
			return
		}
		nom, ok := nomDepot(r.Header.Get(agentproto.EnteteNom))
		if !ok {
			http.Error(w, "nom absent ou refusé", http.StatusBadRequest)
			return
		}
		destination := r.Header.Get(agentproto.EnteteDestination)
		if _, err := agentproto.LireDestination(destination); err != nil {
			http.Error(w, "destination mal formée", http.StatusBadRequest)
			return
		}
		typ := r.Header.Get(agentproto.EnteteTypeDepot)
		if typ != "" && !agentproto.TypeDepotValide(typ) {
			http.Error(w, "type refusé", http.StatusBadRequest)
			return
		}
		attendue, err := hex.DecodeString(r.Header.Get(agentproto.EnteteSHA256))
		if err != nil || len(attendue) != sha256.Size {
			http.Error(w, "empreinte absente ou mal formée", http.StatusBadRequest)
			return
		}
		sha := hex.EncodeToString(attendue)

		x, connue, err := executionDuDepot(ctx, d, boitierID, exec)
		if err != nil {
			erreurDepot(w, err)
			return
		}
		if x.autreBoitier || (!connue && strings.HasPrefix(exec, "h-")) {
			http.Error(w, "exécution inconnue", http.StatusNotFound)
			return
		}
		if connue && x.origine == agentproto.OrigineHub {
			destination = x.destination // the one chosen at launch
		}
		// A configuration (running, startup) never goes into the library, which
		// would serve it in clear without elevation: it only lives in configs
		// (red team J6). Without a destination, neither ranger nor
		// rangerEnAttente copy it.
		if typ == agentproto.TypeDepotRunning || typ == agentproto.TypeDepotStartup {
			destination = ""
		}
		var deja string
		err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(sha256, '') FROM depots WHERE boitier_id = ? AND execution_id = ? AND nom = ?`,
			boitierID, exec, nom).Scan(&deja)
		switch {
		case err == nil && deja == sha:
			w.WriteHeader(http.StatusCreated)
			return
		case err == nil:
			http.Error(w, "autre fichier déjà gardé sous ce nom", http.StatusConflict)
			return
		case !errors.Is(err, sql.ErrNoRows):
			erreurDepot(w, err)
			return
		}
		if r.ContentLength > tailleMaxDepot {
			http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
			return
		}
		temp, taille, somme, err := ecrireTemporaire(d, boitierID, r.Body)
		if err != nil {
			if errors.Is(err, errTropGros) {
				http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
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
		id, chemin, err := enregistrerDepot(ctx, d, boitierID, exec, nom, typ, taille, sha, destination, temp)
		if err != nil {
			mettreDeCote(d, temp)
			if estDoublon(err) {
				http.Error(w, "autre fichier déjà gardé sous ce nom", http.StatusConflict)
				return
			}
			erreurDepot(w, err)
			return
		}
		log.Printf("executions: fichier %q de %s déposé par le boîtier %d (%d octets)", nom, exec, boitierID, taille)
		if err := journal.Ecrire(ctx, d.DB, nil, nomBoitier, &boitierID, "executions.audit.file_deposited", exec+" "+nom); err != nil {
			log.Printf("executions: journal : %v", err)
		}
		// Local execution still unknown: filed on the arrival of its
		// execution.locale (rangerEnAttente), with the rights of whoever launched
		// it.
		if destination != "" && connue {
			ranger(ctx, d, boitierID, x, connue, id, nom, destination, chemin)
		}
		// Typed drop: in addition, a file in the site's Configurations folder
		// (0.7 redesign).
		if typ != "" {
			deposerConfig(ctx, d, boitierID, exec, nom, typ, chemin, id)
		}
		w.WriteHeader(http.StatusCreated)
	})
}

// deposerConfig passes the kept drop (read back decrypted) to
// configs.Deposer and, if it is not already filed elsewhere, attaches the
// created file to it (depots.fichier_id); a failure is recorded, the drop
// stays attached to the execution.
func deposerConfig(ctx context.Context, d *app.Deps, boitierID int64, exec, nom, typ, chemin string, depotID int64) {
	src, err := ouvrirDepot(d, chemin)
	var fichierID int64
	if err == nil {
		fichierID, err = configs.Deposer(ctx, d, boitierID, exec, nom, typ, src)
		src.Close()
	}
	if err == nil && fichierID != 0 {
		_, err = d.DB.ExecContext(ctx, `UPDATE depots SET fichier_id = ? WHERE id = ? AND fichier_id IS NULL`, fichierID, depotID)
	}
	if err != nil {
		log.Printf("executions: configuration %q de %s : %v", nom, exec, err)
	}
}

// nomDepot decodes and checks the name of a dropped file: a simple name,
// without path or control character, 255 bytes at most.
func nomDepot(brut string) (string, bool) {
	nom, err := url.PathUnescape(brut)
	if err != nil {
		return "", false
	}
	nom = strings.TrimSpace(nom)
	if nom == "" || nom == "." || nom == ".." || len(nom) > 255 || !utf8.ValidString(nom) ||
		strings.ContainsAny(nom, `/\`) || strings.ContainsFunc(nom, unicode.IsControl) {
		return "", false
	}
	return nom, true
}

// executionDepot is what the hub knows of a drop's execution.
type executionDepot struct {
	autreBoitier bool
	origine      string
	destination  string
	lanceParID   int64
}

func executionDuDepot(ctx context.Context, d *app.Deps, boitierID int64, id string) (executionDepot, bool, error) {
	var x executionDepot
	var boitier int64
	err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, origine, IFNULL(destination, ''), IFNULL(lance_par, 0) FROM executions WHERE id = ?`, id).
		Scan(&boitier, &x.origine, &x.destination, &x.lanceParID)
	if errors.Is(err, sql.ErrNoRows) {
		return x, false, nil
	}
	if err != nil {
		return x, false, err
	}
	x.autreBoitier = boitier != boitierID
	return x, true, nil
}

// dossierDepots files the encrypted drops under <Donnees>, one folder per
// box; the drops in progress (.depot-*) are hidden.
func dossierDepots(boitierID int64) string {
	return dossierSorties + "/" + itoa(boitierID) + "/depots"
}

// ecrireTemporaire encrypts the body into a hidden file; returns its path
// relative to Donnees, its plaintext size and its SHA-256 sum.
func ecrireTemporaire(d *app.Deps, boitierID int64, src io.Reader) (string, int64, []byte, error) {
	dossier := dossierDepots(boitierID)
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

// mettreDeCote renames a refused or unfinished drop to .echec: never
// deleted, always hidden.
func mettreDeCote(d *app.Deps, chemin string) {
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(complet, complet+".echec"); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("executions: %s : %v", chemin, err)
	}
}

// enregistrerDepot adds the depots row and places the encrypted file
// under its ID; returns the ID and the path.
func enregistrerDepot(ctx context.Context, d *app.Deps, boitierID int64, exec, nom, typ string, taille int64, sha, destination, temp string) (int64, string, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO depots (execution_id, boitier_id, nom, type, taille, sha256, destination, recu_le) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		exec, boitierID, nom, nulSiVide(typ), taille, sha, nulSiVide(destination), time.Now().Unix())
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", err
	}
	chemin := dossierDepots(boitierID) + "/" + itoa(id) + ".rlv"
	if _, err := tx.ExecContext(ctx, `UPDATE depots SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return 0, "", err
	}
	if err := os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))); err != nil {
		return 0, "", err
	}
	if err := tx.Commit(); err != nil {
		os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)))
		return 0, "", err
	}
	return id, chemin, nil
}

func estDoublon(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func erreurDepot(w http.ResponseWriter, err error) {
	log.Printf("executions: dépôt : %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}

// lanceur rereads the account that launched the execution, with its sites
// and its language; nil if it no longer exists or is no longer active.
func lanceur(ctx context.Context, d *app.Deps, id int64) (*app.Utilisateur, string, error) {
	if id == 0 {
		return nil, "", nil
	}
	u := &app.Utilisateur{ID: id}
	var langue string
	var actif bool
	err := d.DB.QueryRowContext(ctx, `SELECT nom, email, role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = utilisateurs.id), tous_sites, actif, langue FROM utilisateurs WHERE id = ?`, id).
		Scan(&u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &actif, &langue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil || !actif {
		return nil, langue, err
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, id)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, "", err
		}
		u.Sites = append(u.Sites, s)
	}
	return u, langue, rows.Err()
}

// ranger copies the drop into its destination's folder, with the rights
// of whoever launched (hub execution) or those of a local execution; a
// refusal is recorded on the drop, which stays attached to the execution.
func ranger(ctx context.Context, d *app.Deps, boitierID int64, x executionDepot, connue bool, depotID int64, nom, destination, chemin string) {
	var u *app.Utilisateur
	langue := i18n.Defaut
	hub := connue && x.origine == agentproto.OrigineHub
	if hub {
		var err error
		var l string
		u, l, err = lanceur(ctx, d, x.lanceParID)
		if err != nil {
			log.Printf("executions: rangement du dépôt %d : %v", depotID, err)
		}
		if l != "" {
			langue = l
		}
	} else if x.lanceParID != 0 {
		var l string
		if d.DB.QueryRowContext(ctx, `SELECT langue FROM utilisateurs WHERE id = ?`, x.lanceParID).Scan(&l) == nil && l != "" {
			langue = l
		}
	}
	ctx = i18n.AvecLangue(ctx, langue)
	noter := func(cle string) {
		if _, err := d.DB.ExecContext(ctx, `UPDATE depots SET erreur_rangement = ? WHERE id = ?`, cle, depotID); err != nil {
			log.Printf("executions: dépôt %d : %v", depotID, err)
		}
	}
	if hub && u == nil {
		noter(rangementRefuse)
		return
	}
	dossier, err := bibliotheque.ResoudreDestination(ctx, d, u, boitierID, destination)
	if err != nil {
		if !errors.Is(err, bibliotheque.ErrDestination) {
			log.Printf("executions: rangement du dépôt %d : %v", depotID, err)
			noter(rangementEchec)
			return
		}
		noter(rangementRefuse)
		return
	}
	// The filed file is attributed to whoever launched: the hub account, or
	// for a local execution the one the agent reported.
	parID := x.lanceParID
	if u != nil {
		parID = u.ID
	}
	var fichierID int64
	for i, n := range []string{nom, nomDistinct(nom, depotID)} {
		var src io.ReadCloser
		if src, err = ouvrirDepot(d, chemin); err != nil {
			break
		}
		fichierID, err = bibliotheque.AjouterFichier(ctx, d, dossier, n, src, parID)
		src.Close()
		if err == nil || i == 1 || !strings.Contains(err.Error(), "existe déjà") {
			break
		}
	}
	if err != nil {
		log.Printf("executions: rangement du dépôt %d : %v", depotID, err)
		noter(rangementEchec)
		return
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE depots SET fichier_id = ?, erreur_rangement = NULL WHERE id = ?`, fichierID, depotID); err != nil {
		log.Printf("executions: dépôt %d : %v", depotID, err)
	}
}

// rangerEnAttente files the execution's drops received before it
// (execution.locale arrived after the files): neither filed nor refused.
func rangerEnAttente(ctx context.Context, d *app.Deps, boitierID int64, exec string) {
	x, connue, err := executionDuDepot(ctx, d, boitierID, exec)
	if err != nil || !connue || x.autreBoitier {
		if err != nil {
			log.Printf("executions: dépôts de %s : %v", exec, err)
		}
		return
	}
	type depot struct {
		id                       int64
		nom, destination, chemin string
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, destination, IFNULL(chemin, '') FROM depots
		WHERE boitier_id = ? AND execution_id = ? AND fichier_id IS NULL AND erreur_rangement IS NULL AND IFNULL(destination, '') <> ''
		ORDER BY id`, boitierID, exec)
	if err != nil {
		log.Printf("executions: dépôts de %s : %v", exec, err)
		return
	}
	var l []depot
	for rows.Next() {
		var p depot
		if err := rows.Scan(&p.id, &p.nom, &p.destination, &p.chemin); err != nil {
			log.Printf("executions: dépôts de %s : %v", exec, err)
			break
		}
		l = append(l, p)
	}
	rows.Close()
	for _, p := range l {
		ranger(ctx, d, boitierID, x, true, p.id, p.nom, p.destination, p.chemin)
	}
}

// nomDistinct returns "rapport-12.md" for "rapport.md" and drop 12.
func nomDistinct(nom string, id int64) string {
	ext := path.Ext(nom)
	if ext == nom {
		ext = ""
	}
	return strings.TrimSuffix(nom, ext) + "-" + itoa(id) + ext
}

// ouvrirDepot returns a drop's decrypted content.
func ouvrirDepot(d *app.Deps, chemin string) (io.ReadCloser, error) {
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		return nil, err
	}
	src, err := d.Cles.Lecteur(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{src, f}, nil
}

// telechargerDepot serves GET /executions/{exec}/files/{depot}, under
// elevation (a dropped configuration carries the device's secrets): the
// decrypted file, as an attachment; logged. A running or startup drop is
// a configuration in clear: right and log of "Télécharger en clair"
// (configs.ClairDepot, red team J6).
func (h *hub) telechargerDepot(w http.ResponseWriter, r *http.Request) {
	auth.ExigerElevation(h.d, h.telechargerDepotEleve)(w, r)
}

func (h *hub) telechargerDepotEleve(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, ok := h.executionVisible(w, r)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("depot"), 10, 64)
	var nom, chemin, typ, sha string
	var taille int64
	var site sql.NullInt64
	err := h.d.DB.QueryRowContext(ctx, `SELECT d.nom, IFNULL(d.taille, 0), IFNULL(d.chemin, ''), IFNULL(d.type, ''), IFNULL(d.sha256, ''), x.site_id
		FROM depots d JOIN executions x ON x.id = d.execution_id WHERE d.id = ? AND d.execution_id = ? AND d.boitier_id = ?`,
		id, x.ID, x.BoitierID).Scan(&nom, &taille, &chemin, &typ, &sha, &site)
	if errors.Is(err, sql.ErrNoRows) || err == nil && chemin == "" {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	config := typ == agentproto.TypeDepotRunning || typ == agentproto.TypeDepotStartup
	if config {
		var siteID *int64
		if site.Valid {
			siteID = &site.Int64
		}
		if err := configs.ClairDepot(ctx, h.d, u, x.BoitierID, siteID, x.ID, nom, typ); errors.Is(err, configs.ErrInterdit) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
			return
		} else if err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	src, err := ouvrirDepot(h.d, chemin)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer src.Close()
	if !config {
		if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &x.BoitierID, "executions.audit.file_downloaded", x.ID+" "+nom); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": nom}))
	w.Header().Set("Content-Length", strconv.FormatInt(taille, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, src); err != nil {
		log.Printf("executions: lecture du dépôt %d : %v", id, err)
	}
}
