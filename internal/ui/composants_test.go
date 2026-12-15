package ui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// tete imitates fiche.TeteBoitier and fiche.TeteSite (the ui package does
// not import them: the templates only read the fields).
type teteBoitier struct {
	ID                                       int64
	Nom                                      string
	SiteID                                   *int64
	Site                                     string
	EnLigne, ViaTunnel                       bool
	VuLe                                     int64
	IPTunnel, CoteClient, Passerelle, Profil string
	Version                                  string
	AMettreAJour                             bool
	ProfilEtat, AgentIndice, SignatureCle    string
	Alertes                                  []struct{ Libelle, Detail string }
	Signature                                string
	PeutAgir                                 bool
	Terminal, Web, Scripts, Outils, Reseau   bool
	Lite                                     bool
	Onglet                                   string
}

type teteSite struct {
	ID                                      int64
	Nom                                     string
	Boitiers, Fichiers, Identifiants, Acces int
	Reseaux, Equipements, Baies, Profils    int
	EnLigne                                 int
	Seul                                    string
	Admin, Valeurs, VoitFichiers            bool
	Onglet                                  string
	Client                                  bool
}

var pagesComposants = fstest.MapFS{
	"gabarits/onglets.html": {Data: []byte(`{{define "contenu"}}{{template "onglets" .Donnees}}{{end}}`)},
	"gabarits/puces.html":   {Data: []byte(`{{define "contenu"}}{{template "puces" .Donnees}}{{end}}`)},
	"gabarits/sousnav.html": {Data: []byte(`{{define "contenu"}}{{template "sousnav-reglages" .Donnees}}{{end}}`)},
	"gabarits/form.html":    {Data: []byte(`{{define "contenu"}}{{template "formulaire-reglages" .Donnees}}{{end}}`)},
	"gabarits/boitier.html": {Data: []byte(`{{define "contenu"}}{{template "tete-boitier" .Donnees}}{{end}}`)},
	"gabarits/site.html":    {Data: []byte(`{{define "contenu"}}{{template "tete-site" .Donnees}}{{end}}`)},
	"gabarits/panneau.html": {Data: []byte(`{{define "contenu"}}<a href="{{avec .Adresse "sel" "4"}}">x</a>{{end}}` +
		`{{define "panneau"}}<aside class="drawer open">{{template "panneau-fermer" (avec .Adresse "sel" "")}}</aside>{{end}}`)},
}

func composant(t *testing.T, page, adresse string, donnees any) string {
	t.Helper()
	g := Analyser(pagesComposants, "gabarits/*.html")
	r := httptest.NewRequest("GET", adresse, nil)
	r = apptest.EnLangue(r, "fr")
	r = r.WithContext(app.AvecUtilisateur(r.Context(), &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}))
	w := httptest.NewRecorder()
	Afficher(w, r, g, page, Page{Donnees: donnees})
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	return w.Body.String()
}

func TestOngletsComposant(t *testing.T) {
	html := composant(t, "onglets", "/", []Onglet{
		{Libelle: "Aperçu", URL: "/sites/1", On: true},
		{Libelle: "Fichiers", URL: "/sites/1/files", Compte: "3"},
	})
	for _, m := range []string{`<nav class="tabs" aria-label="Onglets">`, `<a class="on" href="/sites/1" aria-current="page">Aperçu</a>`,
		`<a href="/sites/1/files">Fichiers <span class="badge">3</span></a>`} {
		if !strings.Contains(html, m) {
			t.Errorf("onglets sans %q :\n%s", m, html)
		}
	}
}

func TestPucesComposant(t *testing.T) {
	html := composant(t, "puces", "/", []Puce{
		{Libelle: "Tous", URL: "/devices", Compte: 3, On: true},
		{Libelle: "En ligne", URL: "/devices?f=on", Compte: 1, Voyant: "ok"},
	})
	for _, m := range []string{`<a class="chip" href="/devices" aria-pressed="true">Tous <b>3</b></a>`,
		`<a class="chip" href="/devices?f=on" aria-pressed="false"><i class="ok"></i>En ligne <b>1</b></a>`} {
		if !strings.Contains(html, m) {
			t.Errorf("puces sans %q :\n%s", m, html)
		}
	}
}

func TestSousNavGroupes(t *testing.T) {
	html := entre(t, composant(t, "sousnav", "/", sousnavReglages(&app.Utilisateur{Role: "admin"}, "users")), `<main class="page">`, `</main>`)
	dansLOrdre(t, html, `<nav class="sub" aria-label="Réglages">`,
		`<span class="g">Parc</span>`, `href="/settings/devices">Boîtiers</a>`, `href="/settings/network">Tunnel et rebond</a>`,
		`<span class="g">Hub</span>`, `<a class="on" href="/settings/users" aria-current="page">Utilisateurs</a>`,
		`href="/settings/notifications">Notifications</a>`, `href="/settings/sources">Sources et signature</a>`, `href="/settings/data">Données</a>`)
	if strings.Count(html, `class="on"`) != 1 {
		t.Errorf("une seule entrée active attendue :\n%s", html)
	}
	// An account only sees the pages its rights open.
	scripts := &app.Utilisateur{Role: "technicien", TousSites: true, Droits: app.Droits{droits.ScriptsGerer: true}}
	html = entre(t, composant(t, "sousnav", "/", sousnavReglages(scripts, "sources")), `<main class="page">`, `</main>`)
	if strings.Count(html, "<a") != 1 || !strings.Contains(html, `href="/settings/sources"`) || strings.Contains(html, "Parc") {
		t.Errorf("sous-navigation d'un compte qui ne gère que les scripts :\n%s", html)
	}
	if entreeReglages(scripts) != "/settings/sources" || entreeReglages(&app.Utilisateur{Role: "technicien"}) != "" {
		t.Error("entrée des Réglages")
	}
}

func TestFormulaireReglages(t *testing.T) {
	html := composant(t, "form", "/", Formulaire{
		Action: "/settings/mail", Elevation: true,
		Champs: []Champ{
			{Libelle: "Serveur", Nom: "serveur", Valeur: `"><b>`, Indice: "smtp.example.com"},
			{Libelle: "Port", Nom: "port", Valeur: "587", Court: true},
			{Libelle: "Authentification", Type: "groupe"},
			{Libelle: "Mot de passe", Nom: "mdp", Type: "password"},
			{Libelle: "Sécurité", Nom: "securite", Type: "select", Options: []Option{{Valeur: "starttls", Libelle: "STARTTLS"}, {Valeur: "tls", Libelle: "TLS", Choisi: true}}},
			{Libelle: "Notes", Nom: "notes", Type: "textarea"},
			{Libelle: "Actif", Nom: "actif", Type: "case", Valeur: "1", Coche: true},
		},
		Boutons: []Bouton{{Libelle: "Enregistrer", Principal: true}, {Libelle: "Envoyer un test", Nom: "action", Valeur: "test"}},
	})
	for _, m := range []string{
		`<form method="post" action="/settings/mail" data-elevation><div class="form">`,
		`<label for="f-serveur">Serveur</label><input class="in" id="f-serveur" name="serveur" type="text" value="&#34;&gt;&lt;b&gt;" placeholder="smtp.example.com">`,
		`<input class="in court" id="f-port" name="port" type="text" value="587">`,
		`<span class="grp">Authentification</span>`,
		`type="password"`,
		`<select class="sel" id="f-securite" name="securite"><option value="starttls">STARTTLS</option><option value="tls" selected>TLS</option></select>`,
		`<textarea class="in" id="f-notes" name="notes" rows="3"></textarea>`,
		`<input id="f-actif" name="actif" type="checkbox" value="1" checked>`,
		`<div class="savebar formbar"><button class="btn sm pri" type="submit">Enregistrer</button><button class="btn sm" type="submit" name="action" value="test">Envoyer un test</button></div></form>`,
	} {
		if !strings.Contains(html, m) {
			t.Errorf("formulaire sans %q :\n%s", m, html)
		}
	}
}

func TestTeteBoitierComposant(t *testing.T) {
	site := int64(1)
	tb := teteBoitier{ID: 4, Nom: "Relais-04", SiteID: &site, Site: "Clinique Nord", EnLigne: true, ViaTunnel: true,
		IPTunnel: "10.77.0.14", CoteClient: "192.0.2.3/24", Profil: "Siège", Version: "0.6.1", AMettreAJour: true,
		Signature: "ui.device.trust.reconnue", PeutAgir: true, Terminal: true, Web: true, Scripts: true, Outils: true, Reseau: true, Onglet: "tools"}
	html := composant(t, "boitier", "/", tb)
	dansLOrdre(t, html, `<div class="crumb"><a href="/devices">Boîtiers</a> / <a href="/sites/1">Clinique Nord</a></div>`,
		`<span class="tape">Relais-04</span>`, `<span class="dot ok"></span>En ligne · tunnel`,
		`<a class="btn" href="/operations/new?device=4">Préparer une opération</a>`,
		`Tunnel <b class="mono">10.77.0.14</b>`, `Côté client <b class="mono">192.0.2.3/24</b>`, `Profil réseau <b>Siège</b>`,
		`Agent <b>0.6.1 <span class="badge up">à mettre à jour</span></b>`, `Signature <b>reconnue</b>`,
		`<nav class="tabs" aria-label="Onglets">`, `href="/devices/4">Aperçu</a>`, `href="/devices/4/terminal">Terminal</a>`,
		`href="/devices/4/scripts">Scripts</a>`, `<a class="on" href="/devices/4/tools" aria-current="page">Outils</a>`,
		`href="/devices/4/network">Réseau</a>`, `href="/devices/4/history">Historique</a>`)
	tb.SiteID, tb.Site, tb.EnLigne, tb.PeutAgir, tb.Onglet = nil, "", false, false, "apercu"
	html = composant(t, "boitier", "/", tb)
	for _, m := range []string{`<a href="/devices">Boîtiers</a> / Sans site`, `<span class="dot off"></span>Hors ligne · vu jamais`,
		`<a class="on" href="/devices/4" aria-current="page">Aperçu</a>`} {
		if !strings.Contains(html, m) {
			t.Errorf("tête sans %q :\n%s", m, html)
		}
	}
	if strings.Contains(html, "Préparer une opération") {
		t.Error("Préparer une opération sans droit d'agir")
	}
}

func TestTeteSiteComposant(t *testing.T) {
	html := composant(t, "site", "/", teteSite{ID: 2, Nom: "Cabinet Est", Boitiers: 2, EnLigne: 1, Fichiers: 5, Identifiants: 1, Acces: 3, Profils: 4, Admin: true, VoitFichiers: true, Onglet: "files"})
	dansLOrdre(t, html, `<header class="tete-site"><div class="crumb"><a href="/sites">Sites</a></div>`, `<h1>Cabinet Est</h1>`,
		`<span class="st"><span class="dot ok"></span>1/2 en ligne</span>`, `href="/sites/2/export.xlsx" data-ouvre="exporter">`,
		`<a class="btn" href="/sites/2/edit">Modifier</a>`, `href="/sites/2">Aperçu</a>`,
		`<a class="on" href="/sites/2/files" aria-current="page">Fichiers <span class="badge">5</span></a>`,
		`href="/sites/2/profiles">Profils réseau <span class="badge">4</span></a>`, `href="/sites/2/credentials">Identifiants <span class="badge">1</span></a>`,
		`href="/sites/2/access">Accès <span class="badge">3</span></a>`, `</nav></header>`)
	html = composant(t, "site", "/", teteSite{ID: 2, Nom: "Cabinet Est", Boitiers: 1, Seul: "Relais-01"})
	if strings.Contains(html, "/edit") || !strings.Contains(html, `<span class="dot off"></span>Relais-01 hors ligne</span>`) || !strings.Contains(html, `href="/sites/2/profiles">Profils réseau</a>`) {
		t.Errorf("technicien, boîtier seul hors ligne, sans modèle :\n%s", html)
	}
	if html := composant(t, "site", "/", teteSite{ID: 2, Nom: "Cabinet Est", Boitiers: 1, EnLigne: 1, Seul: "Relais-01"}); !strings.Contains(html, `<span class="dot ok"></span>Relais-01 en ligne</span>`) {
		t.Errorf("boîtier seul en ligne :\n%s", html)
	}
	if html := composant(t, "site", "/", teteSite{ID: 2, Nom: "Cabinet Est"}); !strings.Contains(html, `<span class="st">0 boîtier</span>`) {
		t.Errorf("sans boîtier :\n%s", html)
	}
	// A client account: the Overview then the documentation tabs only, no
	// state, no export.
	html = composant(t, "site", "/", teteSite{ID: 2, Nom: "Cabinet Est", Boitiers: 1, Seul: "Relais-01", Client: true, Onglet: "networks"})
	dansLOrdre(t, html, `<h1>Cabinet Est</h1></div>`, `href="/sites/2">Aperçu</a>`, `href="/sites/2/networks" aria-current="page">`, `href="/sites/2/equipment">`,
		`href="/sites/2/racks">`, `href="/sites/2/topology">`, `</nav></header>`)
	for _, m := range []string{"Relais-01", "export.xlsx", "/edit", "/files", "/profiles", "/credentials", "/access", "<dialog"} {
		if strings.Contains(html, m) {
			t.Errorf("client header with %q :\n%s", m, html)
		}
	}
}

func TestPanneauFermer(t *testing.T) {
	html := composant(t, "panneau", `/devices?f=on&sel=%22%3E%3Cimg`, nil)
	for _, m := range []string{`<a href="/devices?f=on&amp;sel=4">x</a>`,
		`<aside class="drawer open"><a class="x" href="/devices?f=on" aria-label="Fermer" data-panneau-fermer>×</a></aside>`,
		`<script src="/static/js/panneau.js"></script>`} {
		if !strings.Contains(html, m) {
			t.Errorf("panneau sans %q :\n%s", m, html)
		}
	}
	if strings.Contains(html, "<img") {
		t.Error("valeur d'adresse non échappée")
	}
}

func TestBoxHeaderLiteComponent(t *testing.T) {
	site := int64(1)
	tb := teteBoitier{ID: 4, Nom: "Unifi-01", SiteID: &site, Site: "Clinique Nord", EnLigne: true, Version: "1.4.0",
		Signature: "ui.device.trust.unknown", PeutAgir: true, Terminal: true, Outils: true, Lite: true, Onglet: "apercu"}
	html := composant(t, "boitier", "/", tb)
	dansLOrdre(t, html, `<span class="tape">Unifi-01</span>`, `Agent <b>1.4.0 <span class="badge">lite</span></b>`,
		`href="/devices/4/terminal">Terminal</a>`, `href="/devices/4/tools">Outils</a>`, `href="/devices/4/history">Historique</a>`)
	for _, absent := range []string{`/devices/4/scripts`, `/devices/4/network`, `/devices/4/web`, `/operations/new?device=4`} {
		if strings.Contains(html, absent) {
			t.Errorf("lite box header with %q:\n%s", absent, html)
		}
	}
}
