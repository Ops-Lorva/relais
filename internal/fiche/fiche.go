// Package fiche lit les en-têtes communs des fiches boîtier et site :
// identité, état, réseau, agent, signature et compteurs des onglets. Il
// interroge la base directement et n'importe aucun paquet de
// fonctionnalité, pour que chacun puisse l'utiliser sans cycle.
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

// ErrIntrouvable : la fiche n'existe pas, est révoquée ou n'est pas
// visible par le compte ; la page répond 404 dans les trois cas.
var ErrIntrouvable = errors.New("fiche: introuvable")

// TeteBoitier est l'en-tête de la fiche d'un boîtier (gabarit
// tete-boitier). Onglet est posé par la page : apercu, terminal, web, scripts,
// tools, network ou history.
type TeteBoitier struct {
	ID        int64
	Nom       string
	SiteID    *int64
	Site      string // "" = sans site
	EnLigne   bool
	ViaTunnel bool
	VuLe      int64
	IPTunnel  string
	// CoteClient est la première adresse annoncée par l'agent.
	CoteClient, Passerelle, Profil string
	// ProfilEtat : état du profil actif (actif, essai, retour, echec).
	ProfilEtat string
	Version    string
	// AMettreAJour : l'agent précède agentproto.VersionAgentConnexions ;
	// AgentIndice est alors la clé i18n de ce qui lui manque.
	AMettreAJour bool
	AgentIndice  string
	// Signature est la clé i18n de l'état de confiance envers la clé de
	// publication active (ui.device.trust.*) ; SignatureCle, la clé
	// refusée par le boîtier.
	Signature, SignatureCle string
	PeutAgir                bool
	// Terminal, Web, Outils : onglets que les droits du compte ouvrent.
	Terminal, Web, Outils bool
	// Alertes s'affichent dans la bande d'état ; posées par la page.
	Alertes []Alerte
	Onglet  string
}

// Alerte est un badge d'alerte de la bande d'état, avec son détail.
type Alerte struct {
	Libelle, Detail string
}

// Boitier lit l'en-tête du boîtier id pour u.
func Boitier(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (TeteBoitier, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	var t TeteBoitier
	var site sql.NullInt64
	var reseau, confiance string
	err := d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.ip_tunnel, ''), IFNULL(b.reseau_json, ''),
		IFNULL(b.version_agent, ''), IFNULL(b.profil_actif, ''), IFNULL(b.profil_etat, ''), IFNULL(b.confiance, ''), IFNULL(b.vu_le, 0)
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
		WHERE b.id = ? AND b.revoque_le IS NULL AND `+filtre, append([]any{id}, args...)...).
		Scan(&t.ID, &t.Nom, &site, &t.Site, &t.IPTunnel, &reseau, &t.Version, &t.Profil, &t.ProfilEtat, &confiance, &t.VuLe)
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
		json.Unmarshal([]byte(reseau), &r) // un réseau illisible s'affiche vide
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
	t.Web = u.Peut(droits.WebOuvrir)
	t.Outils = u.Peut(droits.OutilsLancer)
	if t.Signature, t.SignatureCle, err = signature(ctx, d, t.Version, confiance); err != nil {
		return TeteBoitier{}, err
	}
	return t, nil
}

// signature rend la clé i18n de l'état de confiance remonté par l'agent
// envers la clé de publication active, et la clé refusée s'il y en a une.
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

// TeteSite est l'en-tête de la fiche d'un site (gabarit tete-site), avec
// les compteurs de ses onglets. Onglet est posé par la page : apercu,
// networks, files, profiles, credentials ou access.
type TeteSite struct {
	ID                                      int64
	Nom                                     string
	Boitiers, Fichiers, Identifiants, Acces int
	// Reseaux : réseaux et Wi-Fi documentés.
	Reseaux int
	// Equipements : équipements documentés.
	Equipements int
	// Baies : baies documentées.
	Baies int
	// Profils : profils réseau en cours, du site et de ses boîtiers.
	Profils int
	// EnLigne : boîtiers du site en ligne ; Seul, le nom du boîtier quand
	// le site n'en a qu'un.
	EnLigne int
	Seul    string
	Admin   bool
	// Valeurs : l'utilisateur peut afficher les valeurs des identifiants.
	Valeurs bool
	Onglet  string
	// ParDefaut : site par défaut (Bureau), ouvert à tout technicien.
	ParDefaut bool
}

// Site lit l'en-tête du site id pour u.
func Site(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (TeteSite, error) {
	if !auth.PeutVoirSite(u, &id) {
		return TeteSite{}, ErrIntrouvable
	}
	t := TeteSite{ID: id, Admin: u.Peut(droits.SitesGerer), Valeurs: u.Peut(droits.IdentifiantsVoir)}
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
	return t, etatBoitiers(ctx, d, &t)
}

// etatBoitiers compte les boîtiers en ligne du site et retient le nom du
// boîtier quand il est seul.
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
