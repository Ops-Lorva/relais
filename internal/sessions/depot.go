package sessions

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// limiteDepot borne l'enregistrement d'une session déposée (64 Mio).
var limiteDepot int64 = 64 << 20

// limiteMeta borne la partie « meta » d'un dépôt.
const limiteMeta = 4096

// dossierDepots range les sessions déposées par les boîtiers, sous
// <Donnees>/sessions : leur chemin les distingue de celles du hub.
const dossierDepots = "sessions/boitier"

// motifPort est la forme d'un ID de port annoncé par un boîtier.
var motifPort = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// DuBoitier dit si la session a été ouverte sur le boîtier (page web
// locale) et déposée par lui.
func (s session) DuBoitier() bool {
	return s.Chemin.Valid && strings.HasPrefix(s.Chemin.String, dossierDepots+"/")
}

// HandlerDepot reçoit une session de console ouverte sur le boîtier
// (POST /agent/v1/sessions, jeton d'agent, multipart "meta" + "cast") : le
// hub la chiffre et l'ajoute aux sessions du boîtier, origine « boitier ».
// Un dépôt rejoué (réponse perdue) rend 201 sans doubler la session.
func HandlerDepot(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		boitierID, nom, ok := boitierDuJeton(w, r, d)
		if !ok {
			return
		}
		if r.ContentLength > limiteDepot+limiteMeta+64<<10 {
			http.Error(w, "session trop grosse", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limiteDepot+limiteMeta+64<<10)
		mp, err := r.MultipartReader()
		if err != nil {
			http.Error(w, "corps multipart attendu", http.StatusBadRequest)
			return
		}
		part, err := mp.NextPart()
		if err != nil || part.FormName() != "meta" {
			refuserCorps(w, err, "partie meta attendue en premier")
			return
		}
		brut, err := io.ReadAll(io.LimitReader(part, limiteMeta+1))
		if err != nil || len(brut) > limiteMeta {
			refuserCorps(w, err, "meta illisible")
			return
		}
		var m agentproto.SessionLocale
		if err := json.Unmarshal(brut, &m); err != nil || !motifPort.MatchString(m.Port) || m.Debut <= 0 || m.Fin < m.Debut ||
			m.Octets < 0 || len(m.Identifiant) > 64 {
			http.Error(w, "meta invalide", http.StatusBadRequest)
			return
		}
		var deja int
		if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions_terminal WHERE boitier_id = ? AND origine = 'boitier'
			AND port_id = ? AND debut = ? AND IFNULL(technicien, '') = ?`, boitierID, m.Port, m.Debut, m.Identifiant).Scan(&deja); err != nil {
			erreurDepot(w, err)
			return
		}
		if deja > 0 {
			w.WriteHeader(http.StatusCreated)
			return
		}
		part, err = mp.NextPart()
		if err != nil || part.FormName() != "cast" {
			refuserCorps(w, err, "partie cast attendue")
			return
		}
		temp, err := ecrireTemporaire(d, part)
		if err != nil {
			if errors.Is(err, errTropGros) || tropGros(err) {
				http.Error(w, "session trop grosse", http.StatusRequestEntityTooLarge)
				return
			}
			refuserCorps(w, err, "cast illisible")
			return
		}
		id, err := enregistrerDepot(ctx, d, boitierID, nom, m, temp)
		if err != nil {
			mettreDeCote(d, temp)
			erreurDepot(w, err)
			return
		}
		log.Printf("sessions: session locale %d déposée par le boîtier %d (%s)", id, boitierID, m.Port)
		w.WriteHeader(http.StatusCreated)
	})
}

var errTropGros = errors.New("session trop grosse")

func tropGros(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

// boitierDuJeton authentifie le boîtier par son jeton d'agent, avec la
// même règle de source par le tunnel que la connexion des agents.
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
			log.Printf("sessions: journal : %v", err)
		}
		refuserJeton(w)
		return 0, "", false
	}
	return boitierID, nom, true
}

// ecrireTemporaire chiffre l'enregistrement dans un fichier temporaire de
// dossierDepots et rend son chemin relatif à Donnees.
func ecrireTemporaire(d *app.Deps, src io.Reader) (string, error) {
	rep := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossierDepots))
	if err := os.MkdirAll(rep, 0o700); err != nil {
		return "", err
	}
	var hasard [8]byte
	rand.Read(hasard[:])
	chemin := filepath.Join(dossierDepots, ".depot-"+hex.EncodeToString(hasard[:]))
	f, err := os.OpenFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	w, err := d.Cles.Ecrivain(f)
	if err == nil {
		var n int64
		n, err = io.Copy(w, io.LimitReader(src, limiteDepot+1))
		if err == nil && n > limiteDepot {
			err = errTropGros
		}
		if errc := w.Close(); err == nil {
			err = errc
		}
	}
	if errc := f.Close(); err == nil {
		err = errc
	}
	if err != nil {
		mettreDeCote(d, chemin)
		return "", err
	}
	return chemin, nil
}

// mettreDeCote renomme un dépôt inachevé (chemin relatif à Donnees) en
// .echec : jamais supprimé.
func mettreDeCote(d *app.Deps, chemin string) {
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(complet, complet+".echec"); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("sessions: %s : %v", chemin, err)
	}
}

// enregistrerDepot ajoute la ligne sessions_terminal et place le fichier
// chiffré sous son ID.
func enregistrerDepot(ctx context.Context, d *app.Deps, boitierID int64, boitier string, m agentproto.SessionLocale, temp string) (int64, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// L'utilisateur n'est retenu que si l'identifiant annoncé est le sien.
	var ouvertePar *int64
	var u int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM utilisateurs WHERE id = ? AND lower(identifiant) = lower(?)`, m.UtilisateurID, m.Identifiant).Scan(&u)
	switch {
	case err == nil:
		ouvertePar = &u
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	var nomPort string
	if err := tx.QueryRowContext(ctx, `SELECT nom FROM ports_console WHERE boitier_id = ? AND port_id = ?`, boitierID, m.Port).Scan(&nomPort); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		nomPort = m.Port
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO sessions_terminal (boitier_id, port_id, type, ouverte_par, debut, fin, octets, titre, origine, technicien)
		VALUES (?, ?, 'console', ?, ?, ?, ?, ?, 'boitier', ?)`,
		boitierID, m.Port, ouvertePar, m.Debut, m.Fin, m.Octets, boitier+" · "+nomPort, m.Identifiant)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	chemin := dossierDepots + "/" + strconv.FormatInt(id, 10) + ".cast.rlv"
	if _, err := tx.ExecContext(ctx, `UPDATE sessions_terminal SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return 0, err
	}
	if err := os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		mettreDeCote(d, chemin)
		return 0, err
	}
	return id, nil
}

func refuserCorps(w http.ResponseWriter, err error, message string) {
	if tropGros(err) {
		http.Error(w, "session trop grosse", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, message, http.StatusBadRequest)
}

func refuserJeton(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "jeton refusé", http.StatusUnauthorized)
}

func erreurDepot(w http.ResponseWriter, err error) {
	log.Printf("sessions: dépôt : %v", err)
	http.Error(w, "erreur interne", http.StatusInternalServerError)
}
