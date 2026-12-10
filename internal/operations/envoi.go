package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
)

// dureeMaxPlafond: execution duration of a script without a valid
// duree_max (that of executions).
const dureeMaxPlafond = 4 * time.Hour

// message returns the operation message of operation id: never a secret,
// nor the chosen credential (read at launch only).
func message(ctx context.Context, d *app.Deps, id int64) (agentproto.Operation, error) {
	o := agentproto.Operation{ID: id, Params: map[string]string{}}
	var scriptID int64
	var params string
	var fichierID sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(titre, ''), IFNULL(connexion, ''), script_id, IFNULL(params, '{}'), fichier_id, jusqua
		FROM operations WHERE id = ?`, id).Scan(&o.Titre, &o.Connexion, &scriptID, &params, &fichierID, &o.Jusqua); err != nil {
		return o, err
	}
	if err := json.Unmarshal([]byte(params), &o.Params); err != nil {
		return o, err
	}
	var err error
	if o.Script, err = publication.ScriptSigne(ctx, d, scriptID); err != nil {
		return o, err
	}
	var brut string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(manifeste, '') FROM scripts WHERE id = ?`, scriptID).Scan(&brut); err != nil {
		return o, err
	}
	m, err := manifeste.Lire([]byte(brut))
	if err != nil {
		return o, err
	}
	o.Etapes = m.Etapes
	if fichierID.Valid {
		f := agentproto.FichierPreparer{ID: fichierID.Int64, Jusqua: o.Jusqua}
		if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, ''), IFNULL(taille, 0), IFNULL(sha512, ''), IFNULL(md5, '') FROM fichiers WHERE id = ?`,
			fichierID.Int64).Scan(&f.Nom, &f.Taille, &f.SHA512, &f.MD5); err != nil {
			return o, err
		}
		o.Fichiers = []agentproto.FichierPreparer{f}
	}
	return o, nil
}

// agentSansOperations says whether the agent announced by the box
// predates agentproto.VersionAgentOperations.
func agentSansOperations(ctx context.Context, d *app.Deps, boitierID int64) (bool, error) {
	var version string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&version)
	return err == nil && agentproto.AgentSansOperations(version), err
}

// envoyer sends the operation to the box if it is online and sets
// envoyee_le; offline, it goes out at its connection (renvoyer). An agent
// older than 0.6.0 would ignore it: it is closed as a final refusal
// (operation.echec) instead of waiting for its deadline.
func envoyer(ctx context.Context, d *app.Deps, boitierID, id int64) error {
	if d.Agents.Lite(boitierID) {
		return refuser(ctx, d, boitierID, id, ErrLite)
	}
	if ancien, err := agentSansOperations(ctx, d, boitierID); err != nil {
		return err
	} else if ancien {
		return refuser(ctx, d, boitierID, id, ErrAgentAncien)
	}
	if !d.Agents.EnLigne(boitierID) {
		return nil
	}
	o, err := message(ctx, d, id)
	if err != nil {
		return err
	}
	m, err := agentproto.Nouveau(agentproto.TOperation, o)
	if err != nil {
		return err
	}
	if err := d.Agents.Envoyer(boitierID, m); err != nil {
		return nil // gone in the meantime: sent again at its connection
	}
	_, err = d.DB.ExecContext(ctx, `UPDATE operations SET envoyee_le = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// retirer sends operation.annuler to the box, if it is online.
func retirer(d *app.Deps, boitierID, id int64) {
	// A lite box never received it.
	if !d.Agents.EnLigne(boitierID) || d.Agents.Lite(boitierID) {
		return
	}
	m, err := agentproto.Nouveau(agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: id})
	if err == nil {
		err = d.Agents.Envoyer(boitierID, m)
	}
	if err != nil {
		log.Printf("operations: retrait de %d du boîtier %d : %v", id, boitierID, err)
	}
}

// renvoyer sends the connecting box its pending operations (neither
// launched, nor cancelled, nor expired: it replaces the one with the same
// id) and removes those cancelled before their deadline.
func renvoyer(ctx context.Context, d *app.Deps, boitierID int64) error {
	maintenant := time.Now().Unix()
	attente, err := ids(ctx, d, `SELECT id FROM operations WHERE boitier_id = ? AND lancee_le IS NULL AND terminee_le IS NULL
		AND annulee_le IS NULL AND jusqua > ? ORDER BY id`, boitierID, maintenant)
	if err != nil {
		return err
	}
	for _, id := range attente {
		if err := envoyer(ctx, d, boitierID, id); err != nil {
			log.Printf("operations: envoi de %d : %v", id, err)
		}
	}
	annulees, err := ids(ctx, d, `SELECT id FROM operations WHERE boitier_id = ? AND annulee_le IS NOT NULL AND jusqua > ? ORDER BY id`,
		boitierID, maintenant)
	if err != nil {
		return err
	}
	for _, id := range annulees {
		retirer(d, boitierID, id)
	}
	return nil
}

func ids(ctx context.Context, d *app.Deps, requete string, args ...any) ([]int64, error) {
	rows, err := d.DB.QueryContext(ctx, requete, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		l = append(l, id)
	}
	return l, rows.Err()
}

// refusDefinitif: refusal of LancerSysteme that a new press would not
// lift (script removed or unpublished, connection or credential out of
// scope, agent too old); an offline box or a database error would.
var refusDefinitif = []error{executions.ErrIntrouvable, executions.ErrDemande, executions.ErrAgentAncien, executions.ErrNonPublie,
	executions.ErrPublic, executions.ErrNonDeclaree, executions.ErrIdentifiant}

// refuser closes operation id, not yet closed, as a final refusal:
// operation.echec, then operation.annuler to the box.
func refuser(ctx context.Context, d *app.Deps, boitierID, id int64, cause error) error {
	return clore(ctx, d, boitierID, id, ResultatRefus, cause)
}

// identifiantArchive says whether credential id is archived (old global:
// no longer offered anywhere, never reactivated here).
func identifiantArchive(ctx context.Context, d *app.Deps, id int64) (bool, error) {
	var archive bool
	err := d.DB.QueryRowContext(ctx, `SELECT archive_le IS NOT NULL FROM identifiants WHERE id = ?`, id).Scan(&archive)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return archive, err
}

// clore closes operation id, not yet closed, with the given result:
// operation.echec, then operation.annuler to the box.
func clore(ctx context.Context, d *app.Deps, boitierID, id int64, resultat string, cause error) error {
	res, err := d.DB.ExecContext(ctx, `UPDATE operations SET terminee_le = ?, resultat = ? WHERE id = ? AND terminee_le IS NULL`,
		time.Now().Unix(), resultat, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.OperationEchec, BoitierID: &boitierID, Acteur: "client",
		Detail: map[string]string{"operation": fmt.Sprint(id), "erreur": tronquer(cause.Error(), 200)}})
	retirer(d, boitierID, id)
	return nil
}

// Lancer launches operation id at the request of box boitierID (the
// customer's "Démarrer" button): only if it belongs to this box, neither
// cancelled, nor expired, nor already launched. Nothing the box sends
// other than the id counts: script, parameters, connection and credential
// are the prepared ones. The secrets go out with execution.lancer,
// through executions.LancerSysteme. jusqua is pushed back to the latest
// end of the execution, so that the operation stays in progress (rereads
// blocked) until its end. A final refusal closes the operation as failed
// (operation.echec) and removes it from the box.
func Lancer(ctx context.Context, d *app.Deps, boitierID, id int64) (string, error) {
	maintenant := time.Now()
	var boitier, scriptID, jusqua int64
	var lancee, terminee, annulee, identifiant sql.NullInt64
	var connexion, params string
	err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, script_id, IFNULL(connexion, ''), IFNULL(params, '{}'), identifiant_id, jusqua,
		lancee_le, terminee_le, annulee_le FROM operations WHERE id = ?`, id).
		Scan(&boitier, &scriptID, &connexion, &params, &identifiant, &jusqua, &lancee, &terminee, &annulee)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && boitier != boitierID):
		return "", ErrIntrouvable
	case err != nil:
		return "", err
	case annulee.Valid:
		return "", ErrAnnulee
	case lancee.Valid || terminee.Valid:
		return "", ErrDejaLancee
	case jusqua <= maintenant.Unix():
		return "", ErrExpiree
	}
	// Archived credential (old global without a site after migration 730):
	// the launch would fail; the operation is closed "à revoir".
	if identifiant.Valid {
		archive, err := identifiantArchive(ctx, d, identifiant.Int64)
		if err != nil {
			return "", err
		}
		if archive {
			if err := clore(ctx, d, boitierID, id, ResultatARevoir, ErrIdentifiantArchive); err != nil {
				log.Printf("operations: %d : %v", id, err)
			}
			return "", ErrIdentifiantArchive
		}
	}
	p := map[string]string{}
	if err := json.Unmarshal([]byte(params), &p); err != nil {
		return "", err
	}
	// Only once, even for two simultaneous presses.
	res, err := d.DB.ExecContext(ctx, `UPDATE operations SET lancee_le = ? WHERE id = ? AND lancee_le IS NULL AND terminee_le IS NULL
		AND annulee_le IS NULL AND jusqua > ?`, maintenant.Unix(), id, maintenant.Unix())
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errAppuiDouble
	}
	exec, err := executions.LancerSysteme(ctx, d, boitierID, scriptID, p, identifiant.Int64, connexion, executions.DeclencheurClient)
	if err != nil {
		definitif := false
		for _, x := range refusDefinitif {
			definitif = definitif || errors.Is(err, x)
		}
		if !definitif {
			if _, e := d.DB.ExecContext(ctx, `UPDATE operations SET lancee_le = NULL WHERE id = ?`, id); e != nil {
				log.Printf("operations: %d : %v", id, e)
			}
			return "", err
		}
		if e := refuser(ctx, d, boitierID, id, err); e != nil {
			log.Printf("operations: %d : %v", id, e)
		}
		return "", err
	}
	fin := maintenant.Add(dureeScript(ctx, d, scriptID) + time.Minute).Unix()
	if _, err := d.DB.ExecContext(ctx, `UPDATE operations SET execution_id = ?, jusqua = MAX(jusqua, ?) WHERE id = ?`, exec, fin, id); err != nil {
		log.Printf("operations: %d : %v", id, err)
	}
	if err := journal.Ecrire(ctx, d.DB, nil, "client", &boitierID, "operations.audit.started", fmt.Sprintf("%d (%s)", id, exec)); err != nil {
		log.Printf("operations: journal : %v", err)
	}
	return exec, nil
}

// dureeScript returns the script's maximum execution duration
// (duree_max, capped as by executions).
func dureeScript(ctx context.Context, d *app.Deps, scriptID int64) time.Duration {
	var brut string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(manifeste, '') FROM scripts WHERE id = ?`, scriptID).Scan(&brut); err != nil {
		return dureeMaxPlafond
	}
	m, err := manifeste.Lire([]byte(brut))
	if err != nil {
		return dureeMaxPlafond
	}
	t, err := time.ParseDuration(m.DureeMax)
	if err != nil || t <= 0 || t > dureeMaxPlafond {
		return dureeMaxPlafond
	}
	return t
}

// errAppuiDouble: two simultaneous operation.demarrer; the first
// launches, the second removes nothing.
var errAppuiDouble = fmt.Errorf("%w (appui simultané)", ErrDejaLancee)

// surDemarrer handles operation.demarrer: launches the operation; an
// expired, cancelled, already launched or closed operation is removed
// from the box (operation.annuler), which would otherwise believe it
// still ready — the case of an execution.lancer arrived after its answer
// timeout and refused by it. Removing an operation it is already running
// does not stop it.
func surDemarrer(ctx context.Context, d *app.Deps, boitierID, id int64) {
	exec, err := Lancer(ctx, d, boitierID, id)
	switch {
	case err == nil:
		log.Printf("operations: opération %d lancée par le client du boîtier %d (%s)", id, boitierID, exec)
	case errors.Is(err, errAppuiDouble):
		log.Printf("operations: opération %d du boîtier %d : %v", id, boitierID, err)
	case errors.Is(err, ErrExpiree), errors.Is(err, ErrAnnulee), errors.Is(err, ErrDejaLancee):
		retirer(d, boitierID, id)
		log.Printf("operations: opération %d du boîtier %d : %v", id, boitierID, err)
	default:
		log.Printf("operations: opération %d du boîtier %d : %v", id, boitierID, err)
	}
}

// Annuler cancels operation id before its launch: removes it from the box
// and stops serving its file. u must be admin or technician of the box's
// site. A launched operation cannot be cancelled (the execution, on the
// other hand, is cancelled from its page).
func Annuler(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	o, err := lireOperation(ctx, d, u, id)
	if err != nil {
		return err
	}
	if !peutPreparer(u, o.siteID) {
		return ErrInterdit
	}
	switch {
	case o.AnnuleeLe != 0:
		return ErrAnnulee
	case o.LanceeLe != 0 || o.TermineeLe != 0:
		return ErrDejaLancee
	}
	maintenant := time.Now().Unix()
	res, err := d.DB.ExecContext(ctx, `UPDATE operations SET annulee_le = ?, annulee_par = ? WHERE id = ? AND annulee_le IS NULL
		AND lancee_le IS NULL AND terminee_le IS NULL`, maintenant, u.ID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrDejaLancee
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE transferts SET annule_le = ? WHERE id = (SELECT transfert_id FROM operations WHERE id = ?)
		AND annule_le IS NULL`, maintenant, id); err != nil {
		log.Printf("operations: transfert de %d : %v", id, err)
	}
	retirer(d, o.BoitierID, id)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &o.BoitierID, "operations.audit.cancelled", fmt.Sprintf("%d %s", id, o.Titre)); err != nil {
		log.Printf("operations: journal : %v", err)
	}
	return nil
}

func tronquer(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s[:n])
	return string(r[:len(r)-1]) + "…"
}
