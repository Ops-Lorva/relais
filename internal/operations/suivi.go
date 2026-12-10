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

// Results set by the hub (resultat column); otherwise the final state of
// the linked execution (executions.EtatOK, EtatEchec…).
const (
	ResultatExpiree = "expiree"  // never launched before jusqua
	ResultatRefus   = "refus"    // launch refused for good
	ResultatARevoir = "a_revoir" // archived credential: to prepare again
)

// pasSuivi: period of the tracking (missed ends, expirations).
const pasSuivi = time.Minute

// lancementPerdu: an operation marked launched without a linked execution
// beyond this delay (hub stopped during the launch) is closed.
const lancementPerdu = 5 * time.Minute

// Demarrer starts, until ctx is cancelled, the periodic tracking of the
// operations (Suivre).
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

// Suivre closes the operations whose linked execution is finished (missed
// end, execution interrupted or cancelled on the hub), those whose launch
// got lost, "à revoir" those pending whose credential is archived, and
// marks expired those never launched before jusqua.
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

// revoirArchivees closes "à revoir" the pending operations that target an
// archived credential (old global left by migration 730, for lack of a
// site) and removes them from the box: their launch would fail.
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

// conclureExecution closes the operation linked to the box's execution,
// if there is one.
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

// conclure closes the operation if its execution is finished: terminee_le
// (end of the execution), resultat (its state), then operation.terminee
// or operation.echec, only once. An execution.lancer refused by the box
// (code -3: arrived after its timeout) also removes the operation from
// the box (operation.annuler), which would otherwise believe it still
// ready.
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

// operation is an operation read for its pages and its cancellation.
type operation struct {
	ID, BoitierID, ScriptID                                 int64
	Boitier, Titre, Connexion, Script, Fichier, Identifiant string
	PrepareePar, ExecutionID, Resultat                      string
	FichierID                                               int64
	LibererFlash                                            bool
	PrepareeLe, Jusqua, EnvoyeeLe, LanceeLe, TermineeLe     int64
	AnnuleeLe                                               int64
	FichierPret                                             int64  // transfer ready at (0: not yet)
	FichierErreur                                           string // error of the preparation on the box
	siteID                                                  *int64
}

// C returns the connection in the form of the terminal's c parameter.
func (o operation) C() string { return strings.TrimPrefix(o.Connexion, "console:") }

// ARevoir says whether the operation was closed for lack of a usable
// credential (archived credential): to prepare again.
func (o operation) ARevoir() bool { return o.TermineeLe != 0 && o.Resultat == ResultatARevoir }

// Etat returns the key of the displayed state.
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

// lireOperation returns the operation if its box is visible to u;
// ErrIntrouvable otherwise.
func lireOperation(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (operation, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	o, err := scannerOperation(d.DB.QueryRowContext(ctx, requeteOperation+` WHERE o.id = ? AND b.revoque_le IS NULL AND `+filtre,
		append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrIntrouvable
	}
	return o, err
}

// listerOperations returns the operations of the boxes visible to u (of a
// single box if boitierID > 0), the most recent first.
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
