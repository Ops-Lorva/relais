// Package fiche reads the common headers of the box and site sheets:
// identity, state, network, agent, signature and tab counters. It queries
// the database directly and imports no feature package, so that each one
// can use it without a cycle.
package fiche

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// ErrIntrouvable: the sheet does not exist, is revoked or is not visible
// to the account; the page answers 404 in all three cases.
var ErrIntrouvable = errors.New("fiche: introuvable")

// TeteBoitier is the header of a box's sheet (tete-boitier template).
// Onglet is set by the page: apercu, terminal, web, scripts,
// tools, network or history.
type TeteBoitier struct {
	ID        int64
	Nom       string
	SiteID    *int64
	Site      string // "" = no site
	EnLigne   bool
	ViaTunnel bool
	VuLe      int64
	IPTunnel  string
	// CoteClient is the first address announced by the agent.
	CoteClient, Passerelle, Profil string
	// ProfilEtat: state of the active profile (actif, essai, retour, echec).
	ProfilEtat string
	Version    string
	// AMettreAJour: the agent predates agentproto.VersionAgentConnexions;
	// AgentIndice is then the i18n key of what it lacks.
	AMettreAJour bool
	AgentIndice  string
	// Signature is the i18n key of the trust state towards the active
	// publishing key (ui.device.trust.*); SignatureCle, the key refused by
	// the box.
	Signature, SignatureCle string
	PeutAgir                bool
	// Terminal, Web, Scripts, Outils, Reseau: tabs the account's rights
	// open (Scripts also opens preparing an operation).
	Terminal, Web, Scripts, Outils, Reseau bool
	// Lite: lite box (agentproto.ModeLite); neither web screen, scripts,
	// operations nor network profiles.
	Lite bool
	// Alertes are displayed in the status band; set by the page.
	Alertes []Alerte
	Onglet  string
}

// Alerte is an alert badge of the status band, with its detail.
type Alerte struct {
	Libelle, Detail string
}

// Boitier reads the header of box id for u.
func Boitier(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (TeteBoitier, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	var t TeteBoitier
	var site sql.NullInt64
	var reseau, confiance string
	err := d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.ip_tunnel, ''), IFNULL(b.reseau_json, ''),
		IFNULL(b.version_agent, ''), IFNULL(b.profil_actif, ''), IFNULL(b.profil_etat, ''), IFNULL(b.confiance, ''), IFNULL(b.vu_le, 0), b.mode = ?
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
		WHERE b.id = ? AND b.revoque_le IS NULL AND `+filtre, append([]any{agentproto.ModeLite, id}, args...)...).
		Scan(&t.ID, &t.Nom, &site, &t.Site, &t.IPTunnel, &reseau, &t.Version, &t.Profil, &t.ProfilEtat, &confiance, &t.VuLe, &t.Lite)
	if errors.Is(err, sql.ErrNoRows) {
		return TeteBoitier{}, ErrIntrouvable
	}
	if err != nil {
		return TeteBoitier{}, err
	}
	if site.Valid {
		t.SiteID = &site.Int64
	}
	var r agentproto.Reseau
	if reseau != "" {
		json.Unmarshal([]byte(reseau), &r) // an unreadable network is displayed empty
	}
	if len(r.Adresses) > 0 {
		t.CoteClient = r.Adresses[0]
	}
	t.Passerelle = r.Passerelle
	if t.Profil == "" {
		t.Profil = r.Profil
	}
	t.EnLigne = d.Agents.EnLigne(t.ID)
	t.ViaTunnel = t.EnLigne && d.Agents.ViaTunnel(t.ID)
	t.AMettreAJour = agentproto.AgentSansConnexions(t.Version)
	switch {
	case agentproto.AgentTropAncien(t.Version):
		t.AgentIndice = "ui.device.update.tools"
	case agentproto.AgentSansScripts(t.Version):
		t.AgentIndice = "ui.device.update.scripts"
	case agentproto.AgentSansOperations(t.Version):
		t.AgentIndice = "ui.device.update.operations"
	case t.AMettreAJour:
		t.AgentIndice = "ui.device.update.connections"
	}
	t.PeutAgir = auth.PeutAgir(u, t.SiteID)
	t.Terminal = u.PeutUn(droits.ConsoleOuvrir, droits.SSHDeclare)
	// A lite box has no browser of its own: its web screen is the hub's.
	t.Web = u.Peut(droits.WebOuvrir) && (!t.Lite || d.Cfg.ScreenSocket != "")
	t.Scripts = u.Peut(droits.ScriptsLancer) && !t.Lite
	t.Outils = u.Peut(droits.OutilsLancer)
	t.Reseau = u.Peut(droits.ReseauProfil) && !t.Lite
	if t.Signature, t.SignatureCle, err = signature(ctx, d, t.Version, confiance); err != nil {
		return TeteBoitier{}, err
	}
	return t, nil
}

// signature returns the i18n key of the trust state reported by the agent
// towards the active publishing key, and the refused key if there is one.
func signature(ctx context.Context, d *app.Deps, version, brut string) (etat, refusee string, err error) {
	var e agentproto.ConfianceEtat
	if agentproto.AgentSansScripts(version) || brut == "" || json.Unmarshal([]byte(brut), &e) != nil {
		return "ui.device.trust.unknown", "", nil
	}
	if e.Refusee != "" {
		return "ui.device.trust.refusee", e.Refusee, nil
	}
	var active string
	err = d.DB.QueryRowContext(ctx, `SELECT id FROM cles_publication WHERE retiree_le IS NULL ORDER BY cree_le DESC, rowid DESC LIMIT 1`).Scan(&active)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "ui.device.trust.sans_cle", "", nil
	case err != nil:
		return "", "", err
	case slices.Contains(e.Cles, active):
		return "ui.device.trust.reconnue", "", nil
	}
	return "ui.device.trust.autre", "", nil
}

// TeteSite is the header of a site's sheet (tete-site template), with the
// counters of its tabs. Onglet is set by the page: apercu, networks,
// files, profiles, credentials or access.
type TeteSite struct {
	ID                                      int64
	Nom                                     string
	Boitiers, Fichiers, Identifiants, Acces int
	// Reseaux: documented networks and Wi-Fi.
	Reseaux int
	// Equipements: documented devices.
	Equipements int
	// Baies: documented racks.
	Baies int
	// Profils: current network profiles, of the site and of its boxes.
	Profils int
	// EnLigne: online boxes of the site; Seul, the box's name when the site
	// has only one.
	EnLigne int
	Seul    string
	Admin   bool
	// Valeurs: the user can display the credentials' values.
	Valeurs bool
	// VoitFichiers: the user may read the site's files (fichiers.site).
	VoitFichiers bool
	Onglet       string
	// ParDefaut: default site (Bureau), open to any technician.
	ParDefaut bool
	// Client: read by a client account, which only gets the documentation
	// tabs; the counters of the rest stay at zero.
	Client bool
}

// Site reads the header of site id for u.
func Site(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (TeteSite, error) {
	if !auth.CanReadSiteDoc(u, &id) {
		return TeteSite{}, ErrIntrouvable
	}
	t := TeteSite{ID: id, Admin: u.Peut(droits.SitesGerer), Valeurs: u.Peut(droits.IdentifiantsVoir), VoitFichiers: u.Peut(droits.FichiersSite),
		Client: u.IsClient()}
	err := d.DB.QueryRowContext(ctx, `SELECT nom, par_defaut,
		(SELECT COUNT(*) FROM boitiers WHERE site_id = s.id AND revoque_le IS NULL),
		(SELECT COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE o.site_id = s.id),
		(SELECT COUNT(*) FROM identifiants WHERE portee = 'site' AND site_id = s.id AND archive_le IS NULL),
		(SELECT COUNT(*) FROM utilisateurs u WHERE u.actif = 1 AND (u.role = 'admin' OR u.tous_sites = 1
			OR EXISTS (SELECT 1 FROM sites_visibles o WHERE o.utilisateur_id = u.id AND o.site_id = s.id))),
		(SELECT COUNT(*) FROM site_reseaux WHERE site_id = s.id AND retire_le IS NULL)
			+ (SELECT COUNT(*) FROM site_wifi WHERE site_id = s.id AND retire_le IS NULL),
		(SELECT COUNT(*) FROM site_equipements WHERE site_id = s.id AND retire_le IS NULL),
		(SELECT COUNT(*) FROM site_baies WHERE site_id = s.id AND retire_le IS NULL),
		(SELECT COUNT(*) FROM profils_reseau p WHERE (p.site_id = s.id OR p.boitier_id IN (SELECT id FROM boitiers WHERE site_id = s.id AND revoque_le IS NULL)) AND p.remplace_le IS NULL AND p.retire_le IS NULL)
		FROM sites s WHERE s.id = ?`, id).Scan(&t.Nom, &t.ParDefaut, &t.Boitiers, &t.Fichiers, &t.Identifiants, &t.Acces, &t.Reseaux, &t.Equipements, &t.Baies, &t.Profils)
	if errors.Is(err, sql.ErrNoRows) {
		return TeteSite{}, ErrIntrouvable
	}
	if err != nil {
		return TeteSite{}, err
	}
	if t.Client {
		// Neither boxes, files, credentials, profiles nor accounts.
		t.Boitiers, t.Fichiers, t.Identifiants, t.Acces, t.Profils = 0, 0, 0, 0, 0
		return t, nil
	}
	return t, etatBoitiers(ctx, d, &t)
}

// etatBoitiers counts the site's online boxes and keeps the box's name
// when it is alone.
func etatBoitiers(ctx context.Context, d *app.Deps, t *TeteSite) error {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var noms []string
	for rows.Next() {
		var id int64
		var nom string
		if err := rows.Scan(&id, &nom); err != nil {
			return err
		}
		noms = append(noms, nom)
		if d.Agents != nil && d.Agents.EnLigne(id) {
			t.EnLigne++
		}
	}
	if len(noms) == 1 {
		t.Seul = noms[0]
	}
	return rows.Err()
}
