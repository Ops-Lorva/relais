package majagent

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// States of a box in a deployment (deploiement_boitiers.etat), in
// addition to those of agentproto.MajEtat.
const (
	EtatAttente = "attente" // not sent yet
	EtatEnvoye  = "envoye"  // maj.agent sent, nothing reported
	EtatIgnore  = "ignore"  // the box cannot receive this version (raison)
)

// Reasons set by the hub (deploiement_boitiers.raison); the page
// translates them (majagent.reason.<raison>), a reason from the box is
// displayed as is.
const (
	RaisonAgentAncien  = "agent_ancien"  // agent older than 0.5.0
	RaisonArchInconnue = "arch_inconnue" // box architecture unknown
	RaisonSansPaquet   = "sans_paquet"   // no signed package for its architecture
	RaisonSansReponse  = "sans_reponse"  // nothing reported within DelaiSansReponse
	RaisonPlusRecent   = "plus_recent"   // the box runs a more recent version
	// RaisonRetrogradation: anti-rollback refusal reported by the box
	// (agentproto.RaisonMajRetrogradation).
	RaisonRetrogradation = "retrogradation"
	// RaisonLite: lite box, updated on its server (apt or install-lite.sh),
	// never by the hub.
	RaisonLite = "lite"
)

// Policies (maj_agent setting).
const (
	PolitiqueAuto   = "auto"
	PolitiqueManuel = "manuel"
)

// enCours says whether the state is that of an update sent and not
// finished.
func enCours(etat string) bool {
	return etat == EtatEnvoye || etat == agentproto.MajTelecharge || etat == agentproto.MajApplique
}

// echec says whether the state is a reported failure (or one observed by
// the hub).
func echec(etat string) bool { return etat == agentproto.MajRetour || etat == agentproto.MajErreur }

// archBoitier returns the Debian architecture of the box's package: the
// arch column, otherwise the one announced at pairing (log
// gateway.audit.paired, "<hostname> <arch> <version>"), kept afterwards.
// "" if unknown.
func archBoitier(ctx context.Context, d *app.Deps, boitierID int64) (string, error) {
	var arch string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(arch, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&arch); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrIntrouvable
		}
		return "", err
	}
	if arch != "" {
		return arch, nil
	}
	var detail string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(detail, '') FROM journal WHERE boitier_id = ? AND action = 'gateway.audit.paired'
		ORDER BY id DESC LIMIT 1`, boitierID).Scan(&detail)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	f := strings.Fields(detail)
	if len(f) < 2 {
		return "", nil
	}
	if arch = archDebian(f[len(f)-2]); arch == "" {
		return "", nil
	}
	_, err = d.DB.ExecContext(ctx, `UPDATE boitiers SET arch = ? WHERE id = ?`, arch, boitierID)
	return arch, err
}

// archDebian translates the architecture announced by the agent
// (runtime.GOARCH, "armv7" for GOARM=7) into a package architecture; "" if
// no package suits it.
func archDebian(a string) string {
	switch a {
	case "amd64", "arm64":
		return a
	case "armv7":
		return "armhf"
	}
	return ""
}

// signesDe returns the signed packages of version, by architecture.
func signesDe(ctx context.Context, d *app.Deps, version string) (map[string]Paquet, error) {
	ps, err := Paquets(ctx, d)
	if err != nil {
		return nil, err
	}
	m := map[string]Paquet{}
	for _, p := range ps {
		if p.Version == version && p.Signe() {
			m[p.Arch] = p
		}
	}
	return m, nil
}

// cible is a box targeted by a deployment.
type cible struct {
	id           int64
	etat, raison string
}

// lancer starts the deployment of version according to the configured
// policy (maj_agent): the previous unfinished deployments are closed,
// each box whose agent is not already at this version is targeted (or
// set aside with its reason). In auto, the first sending goes out at
// once.
func (s *service) lancer(ctx context.Context, u *app.Utilisateur, version string) (int64, error) {
	signes, err := signesDe(ctx, s.d, version)
	if err != nil {
		return 0, err
	}
	if len(signes) == 0 {
		return 0, ErrNonSigne
	}
	r, err := reglages.Courants(ctx, s.d)
	if err != nil {
		return 0, err
	}
	politique := PolitiqueAuto
	if r.MajAgent == PolitiqueManuel {
		politique = PolitiqueManuel
	}
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id, IFNULL(version_agent, ''), mode = ? FROM boitiers WHERE revoque_le IS NULL ORDER BY id`, agentproto.ModeLite)
	if err != nil {
		return 0, err
	}
	type boitier struct {
		id      int64
		version string
		lite    bool
	}
	var bs []boitier
	for rows.Next() {
		var b boitier
		if err := rows.Scan(&b.id, &b.version, &b.lite); err != nil {
			rows.Close()
			return 0, err
		}
		bs = append(bs, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var cibles []cible
	for _, b := range bs {
		if strings.TrimPrefix(b.version, "v") == version {
			continue
		}
		c := cible{id: b.id, etat: EtatAttente}
		arch, err := archBoitier(ctx, s.d, b.id)
		switch {
		case err != nil:
			return 0, err
		case b.lite || s.d.Agents.Lite(b.id):
			c.etat, c.raison = EtatIgnore, RaisonLite
		case agentproto.AgentSansScripts(b.version):
			c.etat, c.raison = EtatIgnore, RaisonAgentAncien
		case plusRecent(b.version, version):
			c.etat, c.raison = EtatIgnore, RaisonPlusRecent
		case arch == "":
			c.etat, c.raison = EtatIgnore, RaisonArchInconnue
		case signes[arch].ID == 0:
			c.etat, c.raison = EtatIgnore, RaisonSansPaquet
		}
		cibles = append(cibles, c)
	}
	s.mu.Lock()
	id, err := s.creer(ctx, u, version, politique, cibles)
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	journaliser(ctx, s.d, u, nil, "majagent.audit.deployed", version+" "+politique)
	s.avancer(ctx)
	return id, nil
}

func (s *service) creer(ctx context.Context, u *app.Utilisateur, version, politique string, cibles []cible) (int64, error) {
	maintenant := s.maintenant().Unix()
	tx, err := s.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE deploiements SET fini_le = ? WHERE fini_le IS NULL`, maintenant); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO deploiements (version, politique, lance_par, lance_le) VALUES (?, ?, ?, ?)`,
		version, politique, u.ID, maintenant)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, c := range cibles {
		if _, err := tx.ExecContext(ctx, `INSERT INTO deploiement_boitiers (deploiement_id, boitier_id, etat, maj_le, raison)
			VALUES (?, ?, ?, ?, NULLIF(?, ''))`, id, c.id, c.etat, maintenant, c.raison); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// deploiement is a deployment read from the database.
type deploiement struct {
	id                 int64
	version, politique string
	arrete             bool
}

// ligne is the state of a box in a deployment.
type ligne struct {
	boitierID       int64
	etat            string
	majLe, envoyeLe int64
	lot             int64
	envoye          bool
}

func (s *service) lignes(ctx context.Context, dep int64) ([]ligne, error) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT boitier_id, etat, IFNULL(maj_le, 0), IFNULL(envoye_le, 0), IFNULL(lot, 0), envoye_le IS NOT NULL
		FROM deploiement_boitiers WHERE deploiement_id = ? ORDER BY boitier_id`, dep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ligne
	for rows.Next() {
		var x ligne
		if err := rows.Scan(&x.boitierID, &x.etat, &x.majLe, &x.envoyeLe, &x.lot, &x.envoye); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	return l, rows.Err()
}

// avancer moves each unfinished deployment forward: timeout without an
// answer, then, in auto and without a stop, first box or next batch.
func (s *service) avancer(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id, version, politique, arrete_le IS NOT NULL FROM deploiements WHERE fini_le IS NULL ORDER BY id`)
	if err != nil {
		logf("%v", err)
		return
	}
	var deps []deploiement
	for rows.Next() {
		var x deploiement
		if err := rows.Scan(&x.id, &x.version, &x.politique, &x.arrete); err != nil {
			logf("%v", err)
			break
		}
		deps = append(deps, x)
	}
	rows.Close()
	for _, dep := range deps {
		if err := s.avancerUn(ctx, dep); err != nil {
			logf("déploiement %d : %v", dep.id, err)
		}
	}
}

func (s *service) avancerUn(ctx context.Context, dep deploiement) error {
	maintenant := s.maintenant().Unix()
	l, err := s.lignes(ctx, dep.id)
	if err != nil {
		return err
	}
	// A box that turned lite since the launch is set aside: it would never
	// answer.
	for i, x := range l {
		if (x.etat == EtatAttente || enCours(x.etat)) && s.d.Agents.Lite(x.boitierID) {
			if _, err := s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, raison = ?, maj_le = ? WHERE deploiement_id = ? AND boitier_id = ?`,
				EtatIgnore, RaisonLite, maintenant, dep.id, x.boitierID); err != nil {
				return err
			}
			l[i].etat = EtatIgnore
		}
	}
	// An online box silent for too long has failed; an offline box holds
	// nothing back: it will report its state on its return.
	for i, x := range l {
		if enCours(x.etat) && s.d.Agents.EnLigne(x.boitierID) && maintenant-x.majLe >= int64(DelaiSansReponse.Seconds()) {
			if err := s.echouer(ctx, dep, x.boitierID, agentproto.MajErreur, RaisonSansReponse); err != nil {
				return err
			}
			l[i].etat = agentproto.MajErreur
			dep.arrete = dep.arrete || dep.politique == PolitiqueAuto
		}
	}
	if dep.politique != PolitiqueAuto || dep.arrete {
		return nil
	}
	var attente []int64
	restants, envoyes, oks := 0, 0, 0
	var ref, lot int64
	for _, x := range l {
		switch {
		case enCours(x.etat) && s.d.Agents.EnLigne(x.boitierID):
			return nil // we wait for the online boxes to finish
		case enCours(x.etat):
			restants++
		case x.etat == EtatAttente:
			restants++
			if s.d.Agents.EnLigne(x.boitierID) {
				attente = append(attente, x.boitierID)
			}
		case x.etat == agentproto.MajOK:
			oks++
			ref = max(ref, x.majLe)
		}
		if x.envoye {
			envoyes++
			ref = max(ref, x.envoyeLe)
			lot = max(lot, x.lot)
		}
	}
	if restants == 0 {
		_, err := s.d.DB.ExecContext(ctx, `UPDATE deploiements SET fini_le = ? WHERE id = ? AND fini_le IS NULL`, maintenant, dep.id)
		return err
	}
	if len(attente) == 0 {
		return nil
	}
	// First box; then, 10 min without failure after the last sending or
	// success, a batch of 5, or a new first box if none has succeeded yet
	// (the previous one went offline).
	n := 1
	switch {
	case envoyes == 0:
	case maintenant-ref < int64(DelaiLot.Seconds()):
		return nil
	case oks > 0:
		n, lot = TailleLot, lot+1
	}
	for _, id := range attente[:min(n, len(attente))] {
		if err := s.envoyer(ctx, dep, id, &lot); err != nil {
			logf("boîtier %d : %v", id, err)
		}
	}
	return nil
}

// envoyer asks the box for the update to dep.version: the targeted
// version is set before the sending (the box downloads on receipt),
// restored if the sending fails. lot nil: manual sending.
func (s *service) envoyer(ctx context.Context, dep deploiement, boitierID int64, lot *int64) error {
	arch, err := archBoitier(ctx, s.d, boitierID)
	if err != nil {
		return err
	}
	signes, err := signesDe(ctx, s.d, dep.version)
	if err != nil {
		return err
	}
	p, ok := signes[arch]
	if !ok {
		raison := RaisonSansPaquet
		if arch == "" {
			raison = RaisonArchInconnue
		}
		_, err := s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, raison = ?, maj_le = ? WHERE deploiement_id = ? AND boitier_id = ?`,
			EtatIgnore, raison, s.maintenant().Unix(), dep.id, boitierID)
		if err != nil {
			return err
		}
		return ErrNonSigne
	}
	m, err := agentproto.Nouveau(agentproto.TMajAgent, agentproto.MajAgent{ID: p.ID, Version: p.Version, Arch: p.Arch,
		SHA256: p.SHA256, Signature: p.Signature, CleID: p.CleID, Taille: p.Taille})
	if err != nil {
		return err
	}
	var avant sql.NullString
	if err := s.d.DB.QueryRowContext(ctx, `SELECT version_cible FROM boitiers WHERE id = ?`, boitierID).Scan(&avant); err != nil {
		return err
	}
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET version_cible = ? WHERE id = ?`, dep.version, boitierID); err != nil {
		return err
	}
	if err := s.d.Agents.Envoyer(boitierID, m); err != nil {
		if _, e := s.d.DB.ExecContext(ctx, `UPDATE boitiers SET version_cible = ? WHERE id = ?`, avant, boitierID); e != nil {
			logf("boîtier %d : %v", boitierID, e)
		}
		return err
	}
	maintenant := s.maintenant().Unix()
	_, err = s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, maj_id = ?, lot = ?, envoye_le = ?, maj_le = ?, raison = NULL
		WHERE deploiement_id = ? AND boitier_id = ?`, EtatEnvoye, p.ID, lot, maintenant, maintenant, dep.id, boitierID)
	return err
}

// echouer records the box's failure, stops an auto deployment, logs and
// publishes maj_agent.echec.
func (s *service) echouer(ctx context.Context, dep deploiement, boitierID int64, etat, raison string) error {
	maintenant := s.maintenant().Unix()
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, raison = NULLIF(?, ''), maj_le = ? WHERE deploiement_id = ? AND boitier_id = ?`,
		etat, raison, maintenant, dep.id, boitierID); err != nil {
		return err
	}
	if dep.politique == PolitiqueAuto {
		if _, err := s.d.DB.ExecContext(ctx, `UPDATE deploiements SET arrete_le = ? WHERE id = ? AND arrete_le IS NULL`, maintenant, dep.id); err != nil {
			return err
		}
	}
	journaliser(ctx, s.d, nil, &boitierID, "majagent.audit.failed", dep.version+" · "+raison)
	s.d.Evenements.Publier(evenements.Evenement{Type: evenements.MajAgentEchec, BoitierID: &boitierID,
		Detail: map[string]string{"version": dep.version, "raison": raison}})
	return nil
}

// trouver returns the unfinished deployment and the box's state for
// package majID (0: any package), the most recent first.
func (s *service) trouver(ctx context.Context, boitierID, majID int64) (deploiement, string, error) {
	var dep deploiement
	var etat string
	err := s.d.DB.QueryRowContext(ctx, `SELECT d.id, d.version, d.politique, d.arrete_le IS NOT NULL, r.etat
		FROM deploiement_boitiers r JOIN deploiements d ON d.id = r.deploiement_id
		WHERE r.boitier_id = ? AND (? = 0 OR r.maj_id = ?) AND d.fini_le IS NULL ORDER BY d.id DESC LIMIT 1`,
		boitierID, majID, majID).Scan(&dep.id, &dep.version, &dep.politique, &dep.arrete, &etat)
	return dep, etat, err
}

// recevoirEtat follows maj.etat: progress, success, or failure (rollback,
// error) which stops an auto deployment.
func (s *service) recevoirEtat(boitierID int64, m agentproto.Message) {
	var e agentproto.MajEtat
	if err := m.Lire(&e); err != nil {
		logf("boîtier %d : maj.etat illisible : %v", boitierID, err)
		return
	}
	if !slices.Contains([]string{agentproto.MajTelecharge, agentproto.MajApplique, agentproto.MajOK, agentproto.MajRetour, agentproto.MajErreur}, e.Etat) {
		logf("boîtier %d : maj.etat inconnu %q", boitierID, e.Etat)
		return
	}
	ctx := context.Background()
	s.mu.Lock()
	defer s.mu.Unlock()
	dep, avant, err := s.trouver(ctx, boitierID, e.ID)
	if errors.Is(err, sql.ErrNoRows) {
		logf("boîtier %d : maj.etat %s pour le paquet %d, hors déploiement", boitierID, e.Etat, e.ID)
		return
	}
	if err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	if avant == e.Etat {
		return // state already recorded (resent at reconnection)
	}
	if echec(e.Etat) {
		raison := raisonCourte(e.Raison)
		if strings.HasPrefix(raison, agentproto.RaisonMajRetrogradation) {
			raison = RaisonRetrogradation
		}
		if err := s.echouer(ctx, dep, boitierID, e.Etat, raison); err != nil {
			logf("boîtier %d : %v", boitierID, err)
		}
		return
	}
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, maj_le = ?, raison = NULL WHERE deploiement_id = ? AND boitier_id = ?`,
		e.Etat, s.maintenant().Unix(), dep.id, boitierID); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	if e.Etat == agentproto.MajOK {
		journaliser(ctx, s.d, nil, &boitierID, "majagent.audit.updated", e.Version)
	}
}

// plusRecent says whether the agent's version ("v" tolerated) is more
// recent than cible: the box would refuse to go back to it
// (anti-rollback).
func plusRecent(agent, cible string) bool {
	return agent != "" && comparerVersions(strings.TrimPrefix(agent, "v"), cible) > 0
}

// raisonCourte bounds the reason reported by the box.
func raisonCourte(r string) string {
	r = strings.Join(strings.Fields(r), " ")
	if len(r) > 200 {
		r = r[:200]
	}
	return r
}

// connexion counts as up to date a box being updated that comes back
// with the targeted version, even without maj.etat.
func (s *service) connexion(boitierID int64) {
	ctx := context.Background()
	s.mu.Lock()
	defer s.mu.Unlock()
	dep, etat, err := s.trouver(ctx, boitierID, 0)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logf("boîtier %d : %v", boitierID, err)
		}
		return
	}
	if !enCours(etat) {
		return
	}
	var version string
	if err := s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	if strings.TrimPrefix(version, "v") != dep.version {
		return
	}
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE deploiement_boitiers SET etat = ?, maj_le = ?, raison = NULL WHERE deploiement_id = ? AND boitier_id = ?`,
		agentproto.MajOK, s.maintenant().Unix(), dep.id, boitierID); err != nil {
		logf("boîtier %d : %v", boitierID, err)
		return
	}
	journaliser(ctx, s.d, nil, &boitierID, "majagent.audit.updated", version)
}

// lireDeploiement returns unfinished deployment id.
func (s *service) lireDeploiement(ctx context.Context, id int64) (deploiement, error) {
	var dep deploiement
	err := s.d.DB.QueryRowContext(ctx, `SELECT id, version, politique, arrete_le IS NOT NULL FROM deploiements WHERE id = ? AND fini_le IS NULL`, id).
		Scan(&dep.id, &dep.version, &dep.politique, &dep.arrete)
	if errors.Is(err, sql.ErrNoRows) {
		return dep, ErrIntrouvable
	}
	return dep, err
}

// mettreAJour sends the update to a box of the deployment at once (manual
// policy, or new attempt after a failure).
func (s *service) mettreAJour(ctx context.Context, u *app.Utilisateur, depID, boitierID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dep, err := s.lireDeploiement(ctx, depID)
	if err != nil {
		return err
	}
	var etat string
	err = s.d.DB.QueryRowContext(ctx, `SELECT etat FROM deploiement_boitiers WHERE deploiement_id = ? AND boitier_id = ?`, depID, boitierID).Scan(&etat)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIntrouvable
	}
	if err != nil {
		return err
	}
	if err := s.ecarte(ctx, dep, boitierID); err != nil {
		return err
	}
	if !s.d.Agents.EnLigne(boitierID) {
		return ErrHorsLigne
	}
	if err := s.envoyer(ctx, dep, boitierID, nil); err != nil {
		return err
	}
	journaliser(ctx, s.d, u, &boitierID, "majagent.audit.sent", dep.version)
	return nil
}

// ecarte returns the error of the box that cannot receive the
// deployment's version, as at launch (agent, architecture, signed
// package), read now: a box updated on site since is no longer set aside.
func (s *service) ecarte(ctx context.Context, dep deploiement, boitierID int64) error {
	if s.d.Agents.Lite(boitierID) {
		return ErrLite
	}
	var version string
	if err := s.d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ?`, boitierID).Scan(&version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIntrouvable
		}
		return err
	}
	if agentproto.AgentSansScripts(version) {
		return ErrAgentAncien
	}
	if plusRecent(version, dep.version) {
		return ErrPlusRecent
	}
	arch, err := archBoitier(ctx, s.d, boitierID)
	if err != nil {
		return err
	}
	if arch == "" {
		return ErrArchInconnue
	}
	signes, err := signesDe(ctx, s.d, dep.version)
	if err != nil {
		return err
	}
	if signes[arch].ID == 0 {
		return ErrSansPaquet
	}
	return nil
}

// reprendre restarts a stopped deployment; the failed boxes stay so (new
// attempt: mettreAJour).
func (s *service) reprendre(ctx context.Context, u *app.Utilisateur, id int64) error {
	res, err := s.d.DB.ExecContext(ctx, `UPDATE deploiements SET arrete_le = NULL, repris_le = ? WHERE id = ? AND fini_le IS NULL AND arrete_le IS NOT NULL`,
		s.maintenant().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrIntrouvable
	}
	var version string
	s.d.DB.QueryRowContext(ctx, `SELECT version FROM deploiements WHERE id = ?`, id).Scan(&version)
	journaliser(ctx, s.d, u, nil, "majagent.audit.resumed", version)
	s.avancer(ctx)
	return nil
}

// arreter stops a deployment in progress; the sendings made follow their
// course.
func (s *service) arreter(ctx context.Context, u *app.Utilisateur, id int64) error {
	res, err := s.d.DB.ExecContext(ctx, `UPDATE deploiements SET arrete_le = ? WHERE id = ? AND fini_le IS NULL AND arrete_le IS NULL`,
		s.maintenant().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrIntrouvable
	}
	var version string
	s.d.DB.QueryRowContext(ctx, `SELECT version FROM deploiements WHERE id = ?`, id).Scan(&version)
	journaliser(ctx, s.d, u, nil, "majagent.audit.stopped", version)
	return nil
}
