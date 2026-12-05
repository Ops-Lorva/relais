package operations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Résultats posés par le hub (colonne resultat) ; sinon l'état final de
// l'exécution liée (executions.EtatOK, EtatEchec…).
const (
	ResultatExpiree = "expiree"  // jamais lancée avant jusqua
	ResultatRefus   = "refus"    // lancement refusé définitivement
	ResultatARevoir = "a_revoir" // identifiant archivé : à préparer de nouveau
)

// pasSuivi : période du suivi (fins manquées, expirations).
const pasSuivi = time.Minute

// lancementPerdu : une opération marquée lancée sans exécution liée
// au-delà de ce délai (hub arrêté pendant le lancement) est close.
const lancementPerdu = 5 * time.Minute

// Demarrer lance, jusqu'à l'annulation de ctx, le suivi périodique des
// opérations (Suivre).
func Demarrer(ctx context.Context, d *app.Deps) {
	go func() {
		t := time.NewTicker(pasSuivi)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if err := Suivre(ctx, d, now); err != nil {
					log.Printf("operations: suivi : %v", err)
				}
			}
		}
	}()
}

// Suivre clôt les opérations dont l'exécution liée est finie (fin
// manquée, exécution interrompue ou annulée sur le hub), celles dont le
// lancement s'est perdu, « à revoir » celles en attente dont l'identifiant
// est archivé, et marque expirées celles jamais lancées avant jusqua.
func Suivre(ctx context.Context, d *app.Deps, now time.Time) error {
	if err := revoirArchivees(ctx, d, now); err != nil {
		return err
	}
	l, err := ids(ctx, d, `SELECT id FROM operations WHERE execution_id IS NOT NULL AND terminee_le IS NULL`)
	if err != nil {
		return err
	}
	for _, id := range l {
		if err := conclure(ctx, d, id); err != nil {
			log.Printf("operations: %d : %v", id, err)
		}
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE operations SET terminee_le = ?, resultat = ? WHERE lancee_le IS NOT NULL
		AND execution_id IS NULL AND terminee_le IS NULL AND lancee_le < ?`, now.Unix(), ResultatRefus, now.Add(-lancementPerdu).Unix()); err != nil {
		return err
	}
	_, err = d.DB.ExecContext(ctx, `UPDATE operations SET resultat = ? WHERE lancee_le IS NULL AND annulee_le IS NULL AND terminee_le IS NULL
		AND resultat IS NULL AND jusqua <= ?`, ResultatExpiree, now.Unix())
	return err
}

// revoirArchivees clôt « à revoir » les opérations en attente qui visent
// un identifiant archivé (ancien global laissé par la migration 730, faute
// de site) et les retire du boîtier : leur lancement échouerait.
func revoirArchivees(ctx context.Context, d *app.Deps, now time.Time) error {
	rows, err := d.DB.QueryContext(ctx, `SELECT o.id, o.boitier_id FROM operations o JOIN identifiants i ON i.id = o.identifiant_id
		WHERE i.archive_le IS NOT NULL AND o.lancee_le IS NULL AND o.terminee_le IS NULL AND o.annulee_le IS NULL AND o.jusqua > ?`, now.Unix())
	if err != nil {
		return err
	}
	type cible struct{ id, boitier int64 }
	var l []cible
	for rows.Next() {
		var c cible
		if err := rows.Scan(&c.id, &c.boitier); err != nil {
			rows.Close()
			return err
		}
		l = append(l, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range l {
		if err := clore(ctx, d, c.boitier, c.id, ResultatARevoir, ErrIdentifiantArchive); err != nil {
			log.Printf("operations: %d : %v", c.id, err)
		}
	}
	return nil
}

// conclureExecution clôt l'opération liée à l'exécution du boîtier, s'il
// y en a une.
func conclureExecution(ctx context.Context, d *app.Deps, boitierID int64, exec string) error {
	l, err := ids(ctx, d, `SELECT id FROM operations WHERE boitier_id = ? AND execution_id = ? AND terminee_le IS NULL`, boitierID, exec)
	if err != nil {
		return err
	}
	for _, id := range l {
		if err := conclure(ctx, d, id); err != nil {
			return err
		}
	}
	return nil
}

// conclure clôt l'opération si son exécution est finie : terminee_le (fin
// de l'exécution), resultat (son état), puis operation.terminee ou
// operation.echec, une seule fois. Un execution.lancer refusé par le
// boîtier (code -3 : arrivé après son délai) retire aussi l'opération du
// boîtier (operation.annuler), qui sinon la croirait encore prête.
func conclure(ctx context.Context, d *app.Deps, id int64) error {
	var boitierID, fin, code int64
	var exec, etat, erreur, script string
	err := d.DB.QueryRowContext(ctx, `SELECT o.boitier_id, e.id, e.etat, IFNULL(e.fin, 0), IFNULL(e.derniere_erreur, ''),
		TRIM(IFNULL(e.slug, '') || ' ' || IFNULL(e.version, '')), IFNULL(e.code, 0) FROM operations o JOIN executions e ON e.id = o.execution_id WHERE o.id = ?`, id).
		Scan(&boitierID, &exec, &etat, &fin, &erreur, &script, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if etat == executions.EtatPreparation || etat == executions.EtatEnCours {
		return nil
	}
	if fin == 0 {
		fin = time.Now().Unix()
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE operations SET terminee_le = ?, resultat = ? WHERE id = ? AND terminee_le IS NULL`, fin, etat, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	if code == agentproto.CodeLancement {
		retirer(d, boitierID, id)
	}
	e := evenements.Evenement{Type: evenements.OperationTerminee, BoitierID: &boitierID, Acteur: "client",
		Detail: map[string]string{"operation": fmt.Sprint(id), "script": script, "execution": exec}}
	if etat != executions.EtatOK {
		e.Type = evenements.OperationEchec
		if strings.HasPrefix(erreur, "executions.end.") {
			erreur = i18n.T(i18n.Defaut, erreur)
		}
		if erreur != "" {
			e.Detail["erreur"] = tronquer(erreur, 200)
		}
	}
	d.Evenements.Publier(e)
	return nil
}

// operation est une opération lue pour ses pages et son annulation.
type operation struct {
	ID, BoitierID, ScriptID                                 int64
	Boitier, Titre, Connexion, Script, Fichier, Identifiant string
	PrepareePar, ExecutionID, Resultat                      string
	FichierID                                               int64
	LibererFlash                                            bool
	PrepareeLe, Jusqua, EnvoyeeLe, LanceeLe, TermineeLe     int64
	AnnuleeLe                                               int64
	FichierPret                                             int64  // transfert prêt le (0 : pas encore)
	FichierErreur                                           string // erreur de la préparation sur le boîtier
	siteID                                                  *int64
}

// C rend la connexion sous la forme du paramètre c du terminal.
func (o operation) C() string { return strings.TrimPrefix(o.Connexion, "console:") }

// ARevoir dit si l'opération a été close faute d'identifiant utilisable
// (identifiant archivé) : à préparer de nouveau.
func (o operation) ARevoir() bool { return o.TermineeLe != 0 && o.Resultat == ResultatARevoir }

// Etat rend la clé de l'état affiché.
func (o operation) Etat(maintenant int64) string {
	switch {
	case o.AnnuleeLe != 0:
		return "cancelled"
	case o.ARevoir():
		return "review"
	case o.TermineeLe != 0 && o.Resultat == executions.EtatOK:
		return "done"
	case o.TermineeLe != 0:
		return "failed"
	case o.LanceeLe != 0:
		return "running"
	case o.Jusqua <= maintenant:
		return "expired"
	case o.EnvoyeeLe != 0:
		return "sent"
	}
	return "prepared"
}

const requeteOperation = `SELECT o.id, o.boitier_id, o.script_id, b.site_id, IFNULL(b.nom, ''), IFNULL(o.titre, ''), IFNULL(o.connexion, ''),
	IFNULL(s.nom, '') || ' ' || IFNULL(s.version, ''), IFNULL(f.nom, ''), IFNULL(i.nom, ''),
	IFNULL(u.nom, ''), IFNULL(o.execution_id, ''), IFNULL(o.resultat, ''),
	IFNULL(o.fichier_id, 0), o.liberer_flash, IFNULL(o.preparee_le, 0), o.jusqua, IFNULL(o.envoyee_le, 0), IFNULL(o.lancee_le, 0),
	IFNULL(o.terminee_le, 0), IFNULL(o.annulee_le, 0), IFNULL(t.pret_le, 0), IFNULL(t.erreur, '')
	FROM operations o JOIN boitiers b ON b.id = o.boitier_id JOIN scripts s ON s.id = o.script_id
	LEFT JOIN fichiers f ON f.id = o.fichier_id LEFT JOIN identifiants i ON i.id = o.identifiant_id
	LEFT JOIN utilisateurs u ON u.id = o.preparee_par
	LEFT JOIN transferts t ON t.id = o.transfert_id`

func scannerOperation(sc interface{ Scan(...any) error }) (operation, error) {
	var o operation
	var site sql.NullInt64
	err := sc.Scan(&o.ID, &o.BoitierID, &o.ScriptID, &site, &o.Boitier, &o.Titre, &o.Connexion, &o.Script, &o.Fichier, &o.Identifiant,
		&o.PrepareePar, &o.ExecutionID, &o.Resultat, &o.FichierID, &o.LibererFlash, &o.PrepareeLe,
		&o.Jusqua, &o.EnvoyeeLe, &o.LanceeLe, &o.TermineeLe, &o.AnnuleeLe, &o.FichierPret, &o.FichierErreur)
	if site.Valid {
		o.siteID = &site.Int64
	}
	return o, err
}

// lireOperation rend l'opération si son boîtier est visible par u ;
// ErrIntrouvable sinon.
func lireOperation(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (operation, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	o, err := scannerOperation(d.DB.QueryRowContext(ctx, requeteOperation+` WHERE o.id = ? AND b.revoque_le IS NULL AND `+filtre,
		append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrIntrouvable
	}
	return o, err
}

// listerOperations rend les opérations des boîtiers visibles par u (d'un
// seul boîtier si boitierID > 0), les plus récentes d'abord.
func listerOperations(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) ([]operation, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	q := requeteOperation + ` WHERE b.revoque_le IS NULL AND ` + filtre
	if boitierID > 0 {
		q += ` AND o.boitier_id = ?`
		args = append(args, boitierID)
	}
	rows, err := d.DB.QueryContext(ctx, q+` ORDER BY o.id DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []operation
	for rows.Next() {
		o, err := scannerOperation(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, o)
	}
	return l, rows.Err()
}
