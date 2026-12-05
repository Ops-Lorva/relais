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

// dureeMaxPlafond : durée d'exécution d'un script sans duree_max valable
// (celle d'executions).
const dureeMaxPlafond = 4 * time.Hour

// message rend le message operation de l'opération id : jamais de
// secret, ni l'identifiant choisi (lu au lancement seulement).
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

// agentSansOperations dit si l'agent annoncé par le boîtier précède
// agentproto.VersionAgentOperations.
func agentSansOperations(ctx context.Context, d *app.Deps, boitierID int64) (bool, error) {
	var version string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&version)
	return err == nil && agentproto.AgentSansOperations(version), err
}

// envoyer envoie l'opération au boîtier s'il est en ligne et pose
// envoyee_le ; hors ligne, elle part à sa connexion (renvoyer). Un agent
// antérieur à 0.6.0 l'ignorerait : elle est close en refus définitif
// (operation.echec) au lieu d'attendre son échéance.
func envoyer(ctx context.Context, d *app.Deps, boitierID, id int64) error {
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
		return nil // parti entre-temps : renvoyée à sa connexion
	}
	_, err = d.DB.ExecContext(ctx, `UPDATE operations SET envoyee_le = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// retirer envoie operation.annuler au boîtier, s'il est en ligne.
func retirer(d *app.Deps, boitierID, id int64) {
	if !d.Agents.EnLigne(boitierID) {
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

// renvoyer envoie au boîtier qui se connecte ses opérations en attente
// (ni lancées, ni annulées, ni expirées : il remplace celle de même id) et
// retire celles annulées avant leur échéance.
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

// refusDefinitif : refus de LancerSysteme qu'un nouvel appui ne lèverait
// pas (script retiré ou dépublié, connexion ou identifiant hors portée,
// agent trop ancien) ; un boîtier hors ligne ou une erreur de base, si.
var refusDefinitif = []error{executions.ErrIntrouvable, executions.ErrDemande, executions.ErrAgentAncien, executions.ErrNonPublie,
	executions.ErrPublic, executions.ErrNonDeclaree, executions.ErrIdentifiant}

// refuser clôt l'opération id, pas encore close, en refus définitif :
// operation.echec, puis operation.annuler au boîtier.
func refuser(ctx context.Context, d *app.Deps, boitierID, id int64, cause error) error {
	return clore(ctx, d, boitierID, id, ResultatRefus, cause)
}

// identifiantArchive dit si l'identifiant id est archivé (ancien global :
// plus proposé nulle part, jamais réactivé ici).
func identifiantArchive(ctx context.Context, d *app.Deps, id int64) (bool, error) {
	var archive bool
	err := d.DB.QueryRowContext(ctx, `SELECT archive_le IS NOT NULL FROM identifiants WHERE id = ?`, id).Scan(&archive)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return archive, err
}

// clore clôt l'opération id, pas encore close, avec le résultat donné :
// operation.echec, puis operation.annuler au boîtier.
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

// Lancer lance l'opération id à la demande du boîtier boitierID (bouton
// « Démarrer » du client) : seulement si elle est à ce boîtier, ni
// annulée, ni expirée, ni déjà lancée. Rien de ce que le boîtier envoie
// d'autre que l'id ne compte : script, paramètres, connexion et
// identifiant sont ceux préparés. Les secrets partent avec
// execution.lancer, par executions.LancerSysteme. jusqua est reporté à la
// fin au plus tard de l'exécution, pour que l'opération reste en cours
// (relectures bloquées) jusqu'à sa fin. Un refus définitif clôt
// l'opération en échec (operation.echec) et la retire du boîtier.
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
	// Identifiant archivé (ancien global sans site après la migration
	// 730) : le lancement échouerait ; l'opération est close « à revoir ».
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
	// Une seule fois, même pour deux appuis simultanés.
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

// dureeScript rend la durée maximale d'exécution du script (duree_max,
// plafonnée comme par executions).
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

// errAppuiDouble : deux operation.demarrer simultanés ; le premier lance,
// le second ne retire rien.
var errAppuiDouble = fmt.Errorf("%w (appui simultané)", ErrDejaLancee)

// surDemarrer traite operation.demarrer : lance l'opération ; une
// opération expirée, annulée, déjà lancée ou close est retirée du boîtier
// (operation.annuler), qui sinon la croirait encore prête — cas d'un
// execution.lancer arrivé après son délai de réponse et refusé par lui.
// Retirer une opération qu'il exécute déjà ne l'arrête pas.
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

// Annuler annule l'opération id avant son lancement : la retire du
// boîtier et arrête le service de son fichier. u doit être admin ou
// technicien du site du boîtier. Une opération lancée ne s'annule pas
// (l'exécution, elle, s'annule depuis sa page).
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
