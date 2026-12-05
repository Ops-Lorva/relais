package identifiants

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Rangement des anciens identifiants globaux (migration 730) : un global
// employé avant la 0.7 a été copié dans chaque site qui s'en servait ; un
// global jamais employé reste archivé et attend que l'admin le range dans
// un site. Ranger copie l'original (valeurs scellées telles quelles) en
// identifiant du site, copie_de gardant l'original, qui reste archivé.

// ARanger rend les globaux archivés, non retirés, jamais copiés dans un
// site, par nom ; sans valeurs.
func ARanger(ctx context.Context, d *app.Deps) ([]Identifiant, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT g.id, g.nom FROM identifiants g
		WHERE g.portee = 'global' AND g.archive_le IS NOT NULL AND g.retire_le IS NULL
		AND NOT EXISTS (SELECT 1 FROM identifiants c WHERE c.copie_de = g.id)
		ORDER BY g.nom COLLATE NOCASE, g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Identifiant
	for rows.Next() {
		i := Identifiant{Portee: PorteeGlobal}
		if err := rows.Scan(&i.ID, &i.Nom); err != nil {
			return nil, err
		}
		l = append(l, i)
	}
	return l, rows.Err()
}

// ranger copie le global archivé id dans le site siteID et rend l'id de la
// copie ; une copie déjà faite dans ce site est rendue telle quelle.
// ErrIntrouvable : id n'est pas un global archivé non retiré ; ErrPortee :
// site inconnu. Journalise journal.credential_filed (nom seulement).
func ranger(ctx context.Context, d *app.Deps, u *app.Utilisateur, id, siteID int64) (int64, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM identifiants WHERE id = ? AND portee = 'global'
		AND archive_le IS NOT NULL AND retire_le IS NULL`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrIntrouvable
	}
	if err != nil {
		return 0, err
	}
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE id = ?`, siteID).Scan(&n); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrPortee
	}
	var copie int64
	err = d.DB.QueryRowContext(ctx, `SELECT id FROM identifiants WHERE copie_de = ? AND portee = 'site' AND site_id = ?
		AND retire_le IS NULL ORDER BY id LIMIT 1`, id, siteID).Scan(&copie)
	if err == nil {
		return copie, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO identifiants (nom, utilisateur, mdp, enable, cle_ssh, snmp, portee, site_id,
		cree_par, cree_le, modifie_le, copie_de)
		SELECT nom, utilisateur, mdp, enable, cle_ssh, snmp, 'site', ?, ?, ?, ?, id FROM identifiants WHERE id = ?`,
		siteID, u.ID, time.Now().Unix(), time.Now().Unix(), id)
	if err != nil {
		return 0, err
	}
	if copie, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	ecrireJournal(ctx, d, u, Identifiant{Nom: nom}, "journal.credential_filed")
	return copie, nil
}

// rangerPage : POST /sites/{id}/credentials/{cid}/file (admin, élévation).
func rangerPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err == nil {
		_, err = ranger(r.Context(), d, app.UtilisateurDe(r.Context()), id, s.ID)
	} else {
		err = ErrIntrouvable
	}
	switch {
	case errors.Is(err, ErrIntrouvable) || errors.Is(err, ErrPortee):
		introuvable(w, r)
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
	}
}

// rangerListe : POST /sites/credentials/file (admin, élévation), carte
// « À ranger » de la liste des sites : range l'ancien global cid dans le
// site nommé site (casse ignorée), puis mène à ses identifiants.
func rangerListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	var siteID int64
	err := d.DB.QueryRowContext(r.Context(), `SELECT id FROM sites WHERE nom = ? COLLATE NOCASE ORDER BY id LIMIT 1`,
		strings.TrimSpace(r.PostFormValue("site"))).Scan(&siteID)
	if errors.Is(err, sql.ErrNoRows) {
		introuvable(w, r)
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PostFormValue("cid"), 10, 64)
	if err == nil {
		_, err = ranger(r.Context(), d, app.UtilisateurDe(r.Context()), id, siteID)
	} else {
		err = ErrIntrouvable
	}
	switch {
	case errors.Is(err, ErrIntrouvable) || errors.Is(err, ErrPortee):
		introuvable(w, r)
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, (site{ID: siteID}).Chemin(), http.StatusSeeOther)
	}
}
