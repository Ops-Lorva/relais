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

// États d'un boîtier dans un déploiement (deploiement_boitiers.etat), en
// plus de ceux de agentproto.MajEtat.
const (
	EtatAttente = "attente" // pas encore envoyé
	EtatEnvoye  = "envoye"  // maj.agent envoyé, rien remonté
	EtatIgnore  = "ignore"  // le boîtier ne peut pas recevoir cette version (raison)
)

// Raisons posées par le hub (deploiement_boitiers.raison) ; la page les
// traduit (majagent.reason.<raison>), une raison du boîtier s'affiche telle
// quelle.
const (
	RaisonAgentAncien  = "agent_ancien"  // agent antérieur à 0.5.0
	RaisonArchInconnue = "arch_inconnue" // architecture du boîtier inconnue
	RaisonSansPaquet   = "sans_paquet"   // pas de paquet signé pour son architecture
	RaisonSansReponse  = "sans_reponse"  // rien remonté en DelaiSansReponse
	RaisonPlusRecent   = "plus_recent"   // le boîtier tourne une version plus récente
	// RaisonRetrogradation : refus d'anti-retour remonté par le boîtier
	// (agentproto.RaisonMajRetrogradation).
	RaisonRetrogradation = "retrogradation"
)

// Politiques (réglage maj_agent).
const (
	PolitiqueAuto   = "auto"
	PolitiqueManuel = "manuel"
)

// enCours dit si l'état est celui d'une mise à jour envoyée et pas finie.
func enCours(etat string) bool {
	return etat == EtatEnvoye || etat == agentproto.MajTelecharge || etat == agentproto.MajApplique
}

// echec dit si l'état est un échec remonté (ou constaté par le hub).
func echec(etat string) bool { return etat == agentproto.MajRetour || etat == agentproto.MajErreur }

// archBoitier rend l'architecture Debian du paquet du boîtier : la colonne
// arch, sinon celle annoncée à l'appairage (journal gateway.audit.paired,
// « <nom d'hôte> <arch> <version> »), gardée ensuite. "" si inconnue.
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

// archDebian traduit l'architecture annoncée par l'agent (runtime.GOARCH,
// « armv7 » pour GOARM=7) en architecture de paquet ; "" si aucun paquet
// ne lui convient.
func archDebian(a string) string {
	switch a {
	case "amd64", "arm64":
		return a
	case "armv7":
		return "armhf"
	}
	return ""
}

// signesDe rend les paquets signés de version, par architecture.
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

// cible est un boîtier visé par un déploiement.
type cible struct {
	id           int64
	etat, raison string
}

// lancer démarre le déploiement de version selon la politique réglée
// (maj_agent) : les déploiements précédents non finis sont clos, chaque
// boîtier dont l'agent n'est pas déjà à cette version est visé (ou écarté
// avec sa raison). En auto, le premier envoi part tout de suite.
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
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id, IFNULL(version_agent, '') FROM boitiers WHERE revoque_le IS NULL ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type boitier struct {
		id      int64
		version string
	}
	var bs []boitier
	for rows.Next() {
		var b boitier
		if err := rows.Scan(&b.id, &b.version); err != nil {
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

// deploiement est un déploiement lu en base.
type deploiement struct {
	id                 int64
	version, politique string
	arrete             bool
}

// ligne est l'état d'un boîtier dans un déploiement.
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

// avancer fait avancer chaque déploiement non fini : délai sans réponse,
// puis, en auto et sans arrêt, premier boîtier ou lot suivant.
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
	// Un boîtier en ligne muet trop longtemps est en échec ; un boîtier
	// hors ligne ne retient rien : il remontera son état à son retour.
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
			return nil // on attend la fin des boîtiers en ligne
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
	// Premier boîtier ; puis, 10 min sans échec après le dernier envoi ou
	// succès, un lot de 5, ou un nouveau premier boîtier si aucun n'a
	// encore réussi (le précédent est parti hors ligne).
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

// envoyer demande au boîtier la mise à jour vers dep.version : la version
// visée est posée avant l'envoi (le boîtier télécharge dès réception),
// rétablie si l'envoi échoue. lot nil : envoi manuel.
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

// echouer note l'échec du boîtier, arrête un déploiement auto, journalise
// et publie maj_agent.echec.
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

// trouver rend le déploiement non fini et l'état du boîtier pour le
// paquet majID (0 : tout paquet), le plus récent d'abord.
func (s *service) trouver(ctx context.Context, boitierID, majID int64) (deploiement, string, error) {
	var dep deploiement
	var etat string
	err := s.d.DB.QueryRowContext(ctx, `SELECT d.id, d.version, d.politique, d.arrete_le IS NOT NULL, r.etat
		FROM deploiement_boitiers r JOIN deploiements d ON d.id = r.deploiement_id
		WHERE r.boitier_id = ? AND (? = 0 OR r.maj_id = ?) AND d.fini_le IS NULL ORDER BY d.id DESC LIMIT 1`,
		boitierID, majID, majID).Scan(&dep.id, &dep.version, &dep.politique, &dep.arrete, &etat)
	return dep, etat, err
}

// recevoirEtat suit maj.etat : avancement, succès, ou échec (retour,
// erreur) qui arrête un déploiement auto.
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
		return // état déjà noté (renvoyé à la reconnexion)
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

// plusRecent dit si la version de l'agent (« v » toléré) est plus récente
// que cible : le boîtier refuserait d'y revenir (anti-retour).
func plusRecent(agent, cible string) bool {
	return agent != "" && comparerVersions(strings.TrimPrefix(agent, "v"), cible) > 0
}

// raisonCourte borne la raison remontée par le boîtier.
func raisonCourte(r string) string {
	r = strings.Join(strings.Fields(r), " ")
	if len(r) > 200 {
		r = r[:200]
	}
	return r
}

// connexion compte à jour un boîtier en cours de mise à jour qui revient
// avec la version visée, même sans maj.etat.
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

// lireDeploiement rend le déploiement id non fini.
func (s *service) lireDeploiement(ctx context.Context, id int64) (deploiement, error) {
	var dep deploiement
	err := s.d.DB.QueryRowContext(ctx, `SELECT id, version, politique, arrete_le IS NOT NULL FROM deploiements WHERE id = ? AND fini_le IS NULL`, id).
		Scan(&dep.id, &dep.version, &dep.politique, &dep.arrete)
	if errors.Is(err, sql.ErrNoRows) {
		return dep, ErrIntrouvable
	}
	return dep, err
}

// mettreAJour envoie tout de suite la mise à jour à un boîtier du
// déploiement (politique manuelle, ou nouvel essai après un échec).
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

// ecarte rend l'erreur du boîtier qui ne peut pas recevoir la version du
// déploiement, comme au lancement (agent, architecture, paquet signé), lue
// maintenant : un boîtier mis à jour sur place depuis n'est plus écarté.
func (s *service) ecarte(ctx context.Context, dep deploiement, boitierID int64) error {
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

// reprendre relance un déploiement arrêté ; les boîtiers en échec le
// restent (nouvel essai : mettreAJour).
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

// arreter arrête un déploiement en cours ; les envois faits suivent leur
// cours.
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
