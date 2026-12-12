package boitiers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// parPage: rows per page of the history.
const parPage = 50

// History kinds (?k=), in the chips' order.
var genres = []string{"session", "script", "config", "outil"}

// evenement is a row of the box's history: terminal session, script
// execution, saved configuration, prepared operation or tool.
type evenement struct {
	Genre     string // session, script, operation, config, outil
	Temps     int64
	Connexion string // value (console:console1, ssh:…), "shell", or ""
	Quoi      string // script name, operation title, tool type
	Detail    string // target of a tool
	Qui       string
	Ref       string // id of the session, execution, operation, tool
	Etat      string
	Duree     int64 // session: seconds, -1 in progress
	Fichier   int64 // config: file filed in the site
	NomFich   string
	SiteFich  int64
}

// historique returns page (1…) of the box's events, from the most recent
// to the oldest, of kind k ("": all); plus says a page follows. Each
// branch only reads the useful rows through its index (boitier_id,
// time).
func historique(ctx context.Context, d *app.Deps, boitierID int64, k string, page int) ([]evenement, bool, error) {
	q, args := requeteHistorique(boitierID, k, page)
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var l []evenement
	for rows.Next() {
		var e evenement
		if err := rows.Scan(&e.Genre, &e.Temps, &e.Connexion, &e.Quoi, &e.Detail, &e.Qui, &e.Ref, &e.Etat, &e.Duree, &e.Fichier, &e.NomFich, &e.SiteFich); err != nil {
			return nil, false, err
		}
		l = append(l, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	plus := len(l) > parPage
	if plus {
		l = l[:parPage]
	}
	return l, plus, nil
}

// requeteHistorique returns the query of historique and its arguments.
func requeteHistorique(boitierID int64, k string, page int) (string, []any) {
	debut := (page - 1) * parPage
	n := debut + parPage + 1
	var branches []string
	var args []any
	ajouter := func(q string, a ...any) {
		branches = append(branches, "SELECT * FROM ("+q+")")
		args = append(args, a...)
	}
	if k == "" || k == "session" {
		ajouter(`SELECT 'session' AS g, s.debut AS t, CASE s.type WHEN 'shell' THEN 'shell' WHEN 'ssh' THEN IFNULL(s.port_id, '') ELSE 'console:' || IFNULL(s.port_id, '') END AS c,
			'' AS quoi, '' AS detail, COALESCE(u.nom, CASE WHEN s.technicien LIKE 'script:%' THEN (SELECT COALESCE(sc.nom, x.slug) FROM executions x
				LEFT JOIN scripts sc ON sc.id = x.script_id WHERE x.id = substr(s.technicien, 8) AND x.boitier_id = s.boitier_id) END, s.technicien, '') AS qui, CAST(s.id AS TEXT) AS ref, '' AS etat,
			CASE WHEN s.fin IS NULL THEN -1 ELSE s.fin - s.debut END AS duree, 0 AS f, '' AS fn, 0 AS fs
			FROM sessions_terminal s LEFT JOIN utilisateurs u ON u.id = s.ouverte_par
			WHERE s.boitier_id = ? ORDER BY s.debut DESC LIMIT ?`, boitierID, n)
	}
	if k == "" || k == "script" || k == "config" {
		filtre := ""
		switch k {
		case "script":
			filtre = " AND dp.id IS NULL"
		case "config":
			filtre = " AND dp.id IS NOT NULL"
		}
		ajouter(`SELECT CASE WHEN dp.id IS NULL THEN 'script' ELSE 'config' END, IFNULL(x.debut, 0), IFNULL(x.connexion, ''),
			COALESCE(c.nom, x.slug, ''), '', IFNULL(u.nom, IFNULL(x.technicien, '')), x.id, x.etat, 0,
			IFNULL(f.id, 0), IFNULL(f.nom, IFNULL(dp.nom, '')), IFNULL(ds.site_id, 0)
			FROM executions x LEFT JOIN scripts c ON c.id = x.script_id LEFT JOIN utilisateurs u ON u.id = x.lance_par
			LEFT JOIN depots dp ON dp.id = (SELECT id FROM depots WHERE boitier_id = x.boitier_id AND execution_id = x.id AND type IN ('running', 'startup')
				ORDER BY type = 'startup', id LIMIT 1)
			LEFT JOIN fichiers f ON f.id = dp.fichier_id LEFT JOIN dossiers ds ON ds.id = f.dossier_id
			WHERE x.boitier_id = ?`+filtre+` ORDER BY x.debut DESC LIMIT ?`, boitierID, n)
	}
	if k == "" || k == "script" {
		ajouter(`SELECT 'operation', IFNULL(o.preparee_le, 0), IFNULL(o.connexion, ''), COALESCE(NULLIF(o.titre, ''), s.nom, ''), '',
			IFNULL(u.nom, ''), CAST(o.id AS TEXT),
			CASE WHEN o.annulee_le IS NOT NULL THEN 'cancelled'
				WHEN o.terminee_le IS NOT NULL AND o.resultat = 'ok' THEN 'done'
				WHEN o.terminee_le IS NOT NULL THEN 'failed'
				WHEN o.lancee_le IS NOT NULL THEN 'running'
				WHEN o.jusqua <= ? THEN 'expired'
				WHEN o.envoyee_le IS NOT NULL THEN 'sent' ELSE 'prepared' END,
			0, 0, '', 0
			FROM operations o LEFT JOIN scripts s ON s.id = o.script_id LEFT JOIN utilisateurs u ON u.id = o.preparee_par
			WHERE o.boitier_id = ? ORDER BY o.preparee_le DESC LIMIT ?`, time.Now().Unix(), boitierID, n)
	}
	if k == "" || k == "outil" {
		ajouter(`SELECT 'outil', o.lance_le, '', o.type,
			CASE WHEN json_valid(o.params) THEN COALESCE(json_extract(o.params, '$.cible'), json_extract(o.params, '$.nom'), json_extract(o.params, '$.interface'), '') ELSE '' END,
			IFNULL(u.nom, ''), o.id, CASE WHEN o.fini_le IS NULL THEN 'running' WHEN IFNULL(o.erreur, '') != '' THEN 'failed' ELSE 'done' END,
			0, 0, '', 0
			FROM outils_executions o LEFT JOIN utilisateurs u ON u.id = o.lance_par
			WHERE o.boitier_id = ? ORDER BY o.lance_le DESC LIMIT ?`, boitierID, n)
	}
	q := strings.Join(branches, " UNION ALL ") + ` ORDER BY 2 DESC, 7 DESC LIMIT ? OFFSET ?`
	return q, append(args, parPage+1, debut)
}

// ligneHistorique is a row ready to render.
type ligneHistorique struct {
	evenement
	URL, Connexion, Quoi, Lien, LienURL string
}

type vueHistorique struct {
	Tete         fiche.TeteBoitier
	Puces        []ui.Puce
	Lignes       []ligneHistorique
	Avant, Apres string // more recent and older pages
}

// adresseHistorique returns /devices/{id}/history with k and p (p 1
// omitted).
func adresseHistorique(id int64, k string, p int) string {
	q := url.Values{}
	if k != "" {
		q.Set("k", k)
	}
	if p > 1 {
		q.Set("p", strconv.Itoa(p))
	}
	s := "/devices/" + strconv.FormatInt(id, 10) + "/history"
	if e := q.Encode(); e != "" {
		s += "?" + e
	}
	return s
}

// dureeLue returns a readable session duration.
func dureeLue(ctx context.Context, s int64) string {
	switch {
	case s < 0:
		return i18n.TC(ctx, "devices.history.running")
	case s < 60:
		return i18n.TC(ctx, "devices.history.dur.s", s)
	case s < 3600:
		return i18n.TC(ctx, "devices.history.dur.min", s/60)
	}
	return i18n.TC(ctx, "devices.history.dur.h", s/3600, s%3600/60)
}

// pageHistorique serves GET /devices/{id}/history?k=&p=: the box's
// sessions, executions, saved configurations, operations and tools,
// read-only.
func pageHistorique(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	t, err := fiche.Boitier(ctx, d, app.UtilisateurDe(ctx), id)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "devices.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t.Onglet = "history"
	k := r.URL.Query().Get("k")
	if !slices.Contains(genres, k) {
		k = ""
	}
	p, err := strconv.Atoi(r.URL.Query().Get("p"))
	if err != nil || p < 1 || p > 100000 {
		p = 1
	}
	l, plus, err := historique(ctx, d, id, k, p)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	cs, err := connexions.Liste(ctx, d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	noms := map[string]string{"shell": i18n.TC(ctx, "devices.history.shell"), "": i18n.TC(ctx, "devices.history.device")}
	for _, c := range cs {
		noms[c.Valeur] = c.Nom
	}
	v := vueHistorique{Tete: t}
	v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.TC(ctx, "devices.history.all"), URL: adresseHistorique(id, "", 1), On: k == ""})
	for _, g := range genres {
		v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.TC(ctx, "devices.history.kind."+g), URL: adresseHistorique(id, g, 1), On: k == g})
	}
	if p > 1 {
		v.Avant = adresseHistorique(id, k, p-1)
	}
	if plus {
		v.Apres = adresseHistorique(id, k, p+1)
	}
	base := "/devices/" + strconv.FormatInt(id, 10)
	for _, e := range l {
		x := ligneHistorique{evenement: e, Connexion: noms[e.Connexion]}
		if x.Connexion == "" {
			x.Connexion = e.Connexion
		}
		switch e.Genre {
		case "session":
			x.URL = "/sessions/" + e.Ref
			x.Quoi = i18n.TC(ctx, "devices.history.session", dureeLue(ctx, e.Duree))
			x.Lien = i18n.TC(ctx, "devices.history.replay")
		case "config":
			x.URL = "/executions/" + url.PathEscape(e.Ref)
			x.Quoi = i18n.TC(ctx, "devices.history.config_saved")
			if e.Etat != "ok" {
				x.Quoi += " · " + i18n.TC(ctx, "devices.history.state."+e.Etat)
			}
			x.Lien = e.NomFich
			if e.Fichier != 0 && e.SiteFich != 0 {
				x.LienURL = "/sites/" + strconv.FormatInt(e.SiteFich, 10) + "/files?f=" + strconv.FormatInt(e.Fichier, 10)
			}
		case "script":
			x.URL = "/executions/" + url.PathEscape(e.Ref)
			x.Quoi = e.Quoi + " · " + i18n.TC(ctx, "devices.history.state."+e.Etat)
			x.Lien = i18n.TC(ctx, "devices.history.output")
		case "operation":
			x.URL = "/operations/" + e.Ref
			x.Quoi = i18n.TC(ctx, "devices.history.operation", e.Quoi) + " · " + i18n.TC(ctx, "devices.history.op."+e.Etat)
			x.Lien = i18n.TC(ctx, "devices.history.open")
		case "outil":
			x.URL = base + "/tools/runs/" + url.PathEscape(e.Ref)
			x.Quoi = i18n.TC(ctx, "devices.history.tool."+e.Quoi)
			if e.Detail != "" {
				x.Quoi += " " + e.Detail
			}
			if e.Etat != "done" {
				x.Quoi += " · " + i18n.TC(ctx, "devices.history.tool_state."+e.Etat)
			}
			x.Lien = i18n.TC(ctx, "devices.history.result")
		}
		if x.LienURL == "" {
			x.LienURL = x.URL
		}
		v.Lignes = append(v.Lignes, x)
	}
	ui.Afficher(w, r, gabarits, "historique", ui.Page{Titre: t.Nom + " · " + i18n.TC(ctx, "devices.history.title"), Nav: "boitiers", Donnees: v})
}
