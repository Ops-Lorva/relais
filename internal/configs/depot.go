package configs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// tailleMax borne une configuration (une running-config IOS tient en
// quelques centaines de Kio) ; remplacée par les tests.
var tailleMax int64 = 8 << 20

// Refus de Deposer.
var (
	ErrType       = errors.New("configs: type de dépôt inconnu")
	ErrTropGrosse = errors.New("configs: configuration trop grosse")
	ErrExecution  = errors.New("configs: exécution d'un autre boîtier")
)

// dossier range les configurations chiffrées sous <Donnees>.
const dossier = "configs"

// verrou : la recherche de la version précédente et l'ajout ne se
// croisent pas (deux dépôts identiques simultanés : une seule version).
var verrou sync.Mutex

var motifHote = regexp.MustCompile(`(?m)^hostname[ \t]+(\S{1,255})[ \t\r]*$`)

// nomHote rend le hostname déclaré dans la configuration ("" : aucun).
func nomHote(c []byte) string {
	if m := motifHote.FindSubmatch(c); m != nil {
		return string(m[1])
	}
	return ""
}

// typeDuNom devine le type d'un dépôt TFTP d'après son nom.
func typeDuNom(nom string) string {
	n := strings.ToLower(nom)
	switch {
	case strings.Contains(n, "startup"):
		return agentproto.TypeDepotStartup
	case strings.Contains(n, "run"), strings.Contains(n, "confg"), strings.Contains(n, "config"), strings.HasSuffix(n, ".cfg"):
		return agentproto.TypeDepotRunning
	}
	return agentproto.TypeDepotAutre
}

// equipement est l'équipement auquel une configuration est rattachée.
type equipement struct {
	id    int64
	serie string
}

func deposer(ctx context.Context, d *app.Deps, boitierID int64, execID, nom, typ string, r io.Reader) error {
	origine := "script"
	if execID == "" {
		origine = agentproto.OrigineDepotTFTP
		if typ == "" {
			typ = typeDuNom(nom)
		}
	}
	if !agentproto.TypeDepotValide(typ) {
		return ErrType
	}
	contenu, err := io.ReadAll(io.LimitReader(r, tailleMax+1))
	if err != nil {
		return err
	}
	if int64(len(contenu)) > tailleMax {
		return ErrTropGrosse
	}
	s := sha256.Sum256(contenu)
	sha := hex.EncodeToString(s[:])
	hote := nomHote(contenu)

	var nomBoitier string
	var site sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT nom, site_id FROM boitiers WHERE id = ?`, boitierID).Scan(&nomBoitier, &site); err != nil {
		return err
	}
	var eq *equipement
	if execID != "" {
		var boitier int64
		var siteExec sql.NullInt64
		var connexion string
		err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, site_id, IFNULL(connexion, '') FROM executions WHERE id = ?`, execID).
			Scan(&boitier, &siteExec, &connexion)
		switch {
		case errors.Is(err, sql.ErrNoRows): // exécution locale pas encore connue
		case err != nil:
			return err
		case boitier != boitierID:
			return ErrExecution
		default:
			if siteExec.Valid {
				site = siteExec
			}
			if eq, err = parConnexion(ctx, d, boitierID, site, connexion); err != nil {
				return err
			}
		}
	}
	if eq == nil && hote != "" {
		if eq, err = parNomHote(ctx, d, boitierID, site, hote); err != nil {
			return err
		}
	}

	verrou.Lock()
	defer verrou.Unlock()
	maintenant := time.Now().Unix()
	var precedente int64
	var shaPrec string
	if eq != nil {
		err = d.DB.QueryRowContext(ctx, `SELECT id, sha256 FROM configs WHERE equipement_id = ? AND type = ? ORDER BY recue_le DESC, id DESC LIMIT 1`,
			eq.id, typ).Scan(&precedente, &shaPrec)
	} else {
		err = d.DB.QueryRowContext(ctx, `SELECT id, sha256 FROM configs WHERE equipement_id IS NULL AND a_classer = 1 AND boitier_id = ? AND type = ? AND IFNULL(nom, '') = ?
			ORDER BY recue_le DESC, id DESC LIMIT 1`, boitierID, typ, nom).Scan(&precedente, &shaPrec)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && shaPrec == sha {
		_, err := d.DB.ExecContext(ctx, `UPDATE configs SET revue_le = ? WHERE id = ?`, maintenant, precedente)
		return err
	}

	temp, err := ecrireChiffre(d, contenu)
	if err != nil {
		return err
	}
	var eqID, serie any
	aClasser := 1
	if eq != nil {
		eqID, serie, aClasser = eq.id, eq.serie, 0
	}
	var siteID any
	if site.Valid {
		siteID = site.Int64
	}
	var exec any
	if execID != "" {
		exec = execID
	}
	id, err := enregistrer(ctx, d, temp, `INSERT INTO configs (equipement_id, serie, site_id, boitier_id, type, nom, chemin, sha256, taille, execution_id, origine,
		recue_le, revue_le, a_classer, nom_hote) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		eqID, serie, siteID, boitierID, typ, nom, temp, sha, len(contenu), exec, origine, maintenant, maintenant, aClasser, nulSiVide(hote))
	if err != nil {
		mettreDeCote(d, temp)
		return err
	}
	detail := fmt.Sprintf("%d %s (%s)", id, nom, typ)
	if eq != nil {
		detail += " " + eq.serie
	}
	if err := journal.Ecrire(ctx, d.DB, nil, nomBoitier, &boitierID, "configs.audit.received", detail); err != nil {
		log.Printf("configs: journal : %v", err)
	}
	return nil
}

// parConnexion rend l'équipement joint par la connexion de l'exécution :
// port console du boîtier (connexion connue, ou équipement branché), ou
// adresse SSH/telnet d'un équipement du boîtier ou du site. Jamais un
// candidat ; nil sans équipement.
func parConnexion(ctx context.Context, d *app.Deps, boitierID int64, site sql.NullInt64, connexion string) (*equipement, error) {
	typ, cible, ok := strings.Cut(connexion, ":")
	if !ok || cible == "" {
		return nil, nil
	}
	var requetes []struct {
		q    string
		args []any
	}
	ajouter := func(q string, args ...any) {
		requetes = append(requetes, struct {
			q    string
			args []any
		}{q, args})
	}
	switch typ {
	case "console":
		ajouter(`SELECT e.id, e.serie FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.type = 'console' AND c.boitier_id = ? AND c.port_id = ? AND e.candidat = 0 ORDER BY IFNULL(c.vu_le, 0) DESC LIMIT 1`, boitierID, cible)
		ajouter(`SELECT id, serie FROM equipements WHERE boitier_id = ? AND port_id = ? AND candidat = 0 ORDER BY IFNULL(vu_le, 0) DESC LIMIT 1`, boitierID, cible)
		ajouter(`SELECT e.id, e.serie FROM ports_console p JOIN equipements e ON e.serie = p.serie
			WHERE p.boitier_id = ? AND p.port_id = ? AND p.serie <> '' AND e.candidat = 0`, boitierID, cible)
	case "ssh", "telnet":
		ajouter(`SELECT e.id, e.serie FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.type = ? AND c.adresse = ? AND e.candidat = 0 AND (c.boitier_id = ? OR e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
			ORDER BY IFNULL(c.vu_le, 0) DESC LIMIT 1`, typ, cible, boitierID, boitierID, site)
		ajouter(`SELECT id, serie FROM equipements WHERE adresse_gestion = ? AND candidat = 0 AND (boitier_id = ? OR (site_id IS NOT NULL AND site_id = ?))
			ORDER BY IFNULL(vu_le, 0) DESC LIMIT 1`, cible, boitierID, site)
	}
	for _, r := range requetes {
		var e equipement
		err := d.DB.QueryRowContext(ctx, r.q, r.args...).Scan(&e.id, &e.serie)
		if err == nil {
			return &e, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

// parNomHote rend le seul équipement (non candidat) du site du boîtier
// qui porte ce nom (boîtier sans site : ceux du boîtier sans site) ; nil
// si aucun ou plusieurs. Jamais l'équipement d'un autre site, même
// branché sur le boîtier : le nom vient du fichier, pas d'une connexion.
func parNomHote(ctx context.Context, d *app.Deps, boitierID int64, site sql.NullInt64, hote string) (*equipement, error) {
	q, arg := `site_id = ?`, any(site.Int64)
	if !site.Valid {
		q, arg = `site_id IS NULL AND boitier_id = ?`, boitierID
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, serie FROM equipements WHERE nom = ? COLLATE NOCASE AND candidat = 0
		AND `+q+` LIMIT 2`, hote, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var trouves []equipement
	for rows.Next() {
		var e equipement
		if err := rows.Scan(&e.id, &e.serie); err != nil {
			return nil, err
		}
		trouves = append(trouves, e)
	}
	if err := rows.Err(); err != nil || len(trouves) != 1 {
		return nil, err
	}
	return &trouves[0], nil
}

// ecrireChiffre chiffre le contenu dans un fichier caché ; rend son chemin
// relatif à Donnees.
func ecrireChiffre(d *app.Deps, contenu []byte) (string, error) {
	if err := os.MkdirAll(filepath.Join(d.Cfg.Donnees, dossier), 0o700); err != nil {
		return "", err
	}
	var hasard [8]byte
	rand.Read(hasard[:])
	chemin := dossier + "/.config-" + hex.EncodeToString(hasard[:])
	f, err := os.OpenFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	cw, err := d.Cles.Ecrivain(f)
	if err == nil {
		_, err = io.Copy(cw, bytes.NewReader(contenu))
		if errc := cw.Close(); err == nil {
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

// enregistrer ajoute la ligne (chemin provisoire temp), puis place le
// fichier sous configs/<id>.rlv ; rend l'id.
func enregistrer(ctx context.Context, d *app.Deps, temp, q string, args ...any) (int64, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	chemin := dossier + "/" + strconv.FormatInt(id, 10) + ".rlv"
	if _, err := tx.ExecContext(ctx, `UPDATE configs SET chemin = ? WHERE id = ?`, chemin, id); err != nil {
		return 0, err
	}
	src, dst := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(temp)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(src, dst); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		os.Rename(dst, src)
		return 0, err
	}
	return id, nil
}

// mettreDeCote renomme un fichier inachevé en .echec : jamais supprimé.
func mettreDeCote(d *app.Deps, chemin string) {
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.Rename(complet, complet+".echec"); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("configs: %s : %v", chemin, err)
	}
}

// lire rend le contenu en clair de la configuration gardée sous chemin.
func lire(d *app.Deps, chemin string) ([]byte, error) {
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := d.Cles.Lecteur(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(r, tailleMax+1))
}

func nulSiVide(s string) any {
	if s == "" {
		return nil
	}
	return s
}
