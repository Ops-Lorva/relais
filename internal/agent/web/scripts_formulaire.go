package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Start form of a script on the local page: the hub's
// (formulaire.Construire), without a vault. Outside the hub, a
// credential parameter is typed by hand (user, masked password, masked
// enable) in fields <id>__user, <id>__pass, <id>__enable; the values go
// into the request's secrets and are neither redisplayed nor kept.

// Fields of a credential typed by hand, and the variable of each
// (agentproto.VariableIdentifiant).
var champsIdentifiant = []struct{ Suffixe, Variable string }{
	{"__user", "USER"}, {"__pass", "PASS"}, {"__enable", "ENABLE"},
}

// destinationAucune: "execution only" in the form; an empty value would
// take the default destination.
const destinationAucune = "aucune"

// prefixeErreurs: the form's errors (formulaire.Erreur… keys) are
// translated under box.scripts.form.error.*.
const prefixeErreurs = "box.scripts."

// listeLue is a source: script list read from the script (--lister).
type listeLue struct {
	options []formulaire.Option
	erreur  string
	lue     time.Time
}

// groupeVue groups choices of a list for display.
type groupeVue struct {
	Nom     string
	Options []formulaire.Option
}

// champVue is a field ready to render.
type champVue struct {
	formulaire.Champ
	Groupes  []groupeVue
	Valeurs  []string // posted values, redisplayed (never a secret)
	Saisie   string   // free input redisplayed
	Erreur   string   // translated
	ListeErr string   // read of a source: script list
}

// Choisi says whether value v is chosen (posted, otherwise by default).
func (c champVue) Choisi(v string) bool {
	if c.Valeurs != nil {
		return slices.Contains(c.Valeurs, v)
	}
	return c.Defaut != nil && fmt.Sprint(c.Defaut) == v
}

// Valeur returns the redisplayed value, otherwise the default.
func (c champVue) Valeur() string {
	if len(c.Valeurs) > 0 {
		return c.Valeurs[0]
	}
	if c.Defaut != nil && c.Type != "mot_de_passe" {
		if _, ok := c.Defaut.(bool); !ok {
			return fmt.Sprint(c.Defaut)
		}
	}
	return ""
}

// Coche says whether a box is ticked.
func (c champVue) Coche() bool {
	if c.Valeurs != nil {
		return len(c.Valeurs) > 0 && c.Valeurs[0] == "true"
	}
	b, _ := c.Defaut.(bool)
	return b
}

// EstListe says whether the field renders as a list.
func (c champVue) EstListe() bool {
	switch c.Type {
	case "choix", "fichier", "port_console", formulaire.TypeConnexion:
		return true
	}
	return c.Source != ""
}

// TypeSaisie returns the HTML type of a simple field.
func (c champVue) TypeSaisie() string {
	switch c.Type {
	case "nombre", "vlan":
		return "number"
	case "mot_de_passe":
		return "password"
	}
	return "text"
}

// donneesFormulaire: a script's page.
type donneesFormulaire struct {
	Script scripts.Script
	Client bool
	Champs []champVue
	Action string
	Relire bool // a source: script list can be reread
	// Lecture: lists are read from the connection's device (data-lecture);
	// Connexion: that connection; RelireEquipement: a list is missing or too
	// old and the inventory can be run again; RelireAction: where to post
	// it; Relecture: execution started.
	Lecture          bool
	Connexion        string
	RelireEquipement bool
	RelireAction     string
	Relecture        string
}

func (p *pageScripts) scriptDemande(r *http.Request) (scripts.Script, bool) {
	_, tech := identiteDe(r.Context())
	return p.script(r.PathValue("slug"), r.PathValue("version"), r.URL.Query().Get("local") == "1", tech)
}

func (p *pageScripts) formulaire(w http.ResponseWriter, r *http.Request) {
	s, ok := p.scriptDemande(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("relire") == "1" {
		p.oublierListes(s)
	}
	_, tech := identiteDe(r.Context())
	p.afficherFormulaire(w, r, s, p.champs(r, s, tech), nil, nil, http.StatusOK, "")
}

// champs builds s's form.
func (p *pageScripts) champs(r *http.Request, s scripts.Script, technicien bool) []formulaire.Champ {
	return formulaire.Construire(s.Manifeste, p.contexte(r, s, technicien))
}

// contexte: the box's ports and network interfaces, devices seen
// (neighbours, gateway, hosts of the last scan) reachable over SSH, lists
// read from the script; offline destinations (site, library, execution
// only) for a technician. No credential: no vault on the box.
func (p *pageScripts) contexte(r *http.Request, s scripts.Script, technicien bool) formulaire.Contexte {
	langue := langueDe(r)
	e := p.a.s.Etat()
	c := formulaire.Contexte{ModeTechnicien: technicien, Listes: map[string][]formulaire.Option{}}
	for _, i := range e.Reseau.Interfaces {
		c.InterfacesBoitier = append(c.InterfacesBoitier, formulaire.OptionInterface(i.Nom, i.Adresses))
	}
	for _, port := range e.Ports {
		lib := port.ID
		if port.Nom != "" {
			lib += " · " + port.Nom
		}
		c.Ports = append(c.Ports, formulaire.Option{Valeur: port.ID, Libelle: lib, Groupe: i18n.T(langue, "box.scripts.group.ports")})
	}
	if technicien {
		vus := map[string]bool{}
		ajouter := func(adresse, nom string) {
			if adresse == "" || vus[adresse] {
				return
			}
			vus[adresse] = true
			lib := adresse
			if nom != "" {
				lib += " · " + nom
			}
			c.Connexions = append(c.Connexions, formulaire.Option{Valeur: "ssh:" + adresse, Libelle: "SSH " + lib,
				Groupe: i18n.T(langue, "box.scripts.group.hosts")})
		}
		for _, v := range e.Reseau.Voisins {
			ajouter(v.Adresse, v.Nom)
		}
		if e.Reseau.Voisin != nil {
			ajouter(e.Reseau.Voisin.Adresse, e.Reseau.Voisin.Nom)
		}
		ajouter(e.Reseau.Passerelle, i18n.T(langue, "box.tools.gateway"))
		var dernier *outils.Resultat
		var resultats []outils.Resultat
		if o := p.a.s.Outils(); o != nil {
			resultats = o.Liste()
		}
		for i, x := range resultats {
			if x.Type == "scan" && (dernier == nil || x.Debut > dernier.Debut) {
				dernier = &resultats[i]
			}
		}
		if dernier != nil {
			for _, h := range dernier.Hotes {
				ajouter(h.IP, h.Nom)
			}
		}
		c.Destinations = []formulaire.Option{
			{Valeur: agentproto.DestinationSite, Libelle: i18n.T(langue, "box.scripts.destination.site")},
			{Valeur: agentproto.DestinationBibliotheque, Libelle: i18n.T(langue, "box.scripts.destination.library")},
			{Valeur: destinationAucune, Libelle: i18n.T(langue, "box.scripts.destination.none")},
		}
		c.DestinationDefaut = agentproto.DestinationSite
	}
	for _, prm := range s.Manifeste.Parametres {
		if prm.Source == "script" {
			c.Listes[prm.ID] = p.listeScript(r, s, prm.ID).options
		}
	}
	// Interfaces and VLANs: the last inventory read kept by the box for the
	// chosen connection (or the only one offered), hub or not.
	if formulaire.LuesSurEquipement(s.Manifeste) {
		cx := formulaire.ConnexionChoisie(formulaire.Construire(s.Manifeste, c), connexionDemandee(r))
		scripts.ListesLues(p.moteur(), s.Manifeste, &c, cx)
	}
	return c
}

// connexionDemandee returns the form's connection: posted (free input
// first), otherwise ?connexion=; "": none.
func connexionDemandee(r *http.Request) string {
	if r.Method != http.MethodPost {
		return r.URL.Query().Get("connexion")
	}
	for _, k := range []string{formulaire.ChampConnexion + "__libre", formulaire.ChampConnexion, "connexion"} {
		if v := strings.TrimSpace(r.PostFormValue(k)); v != "" {
			return v
		}
	}
	return ""
}

// inventaire returns the inventory script the mode allows to start.
func (p *pageScripts) inventaire(technicien bool) (scripts.Script, bool) {
	var l []scripts.Script
	for _, s := range p.moteur().Lister(technicien) {
		if technicien || permisEnModeClient(s) {
			l = append(l, s)
		}
	}
	return scripts.Inventaire(l)
}

// adresseFormulaire returns the page of s's form, with q.
func adresseFormulaire(s scripts.Script, q url.Values) string {
	if s.Local {
		q.Set("local", "1")
	}
	a := "/scripts/lancer/" + s.Slug + "/" + s.Version
	if len(q) > 0 {
		a += "?" + q.Encode()
	}
	return a
}

// relire runs the inventory again (the role's script, allowed in the
// mode) on the connection of s's form, one of whose lists is missing or
// too old, then comes back to the form with a link to the reread.
func (p *pageScripts) relire(w http.ResponseWriter, r *http.Request) {
	s, ok := p.scriptDemande(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		mauvaiseRequete(w, r, err)
		return
	}
	langue := langueDe(r)
	id, tech := identiteDe(r.Context())
	champs := p.champs(r, s, tech)
	inv, ok := p.inventaire(tech)
	cx := ""
	for _, c := range champs {
		if c.ID == formulaire.ChampConnexion {
			c.VisibleSi = nil
			if v, errs := formulaire.Valider([]formulaire.Champ{c}, map[string][]string{c.ID: {r.PostFormValue("connexion")}}); len(errs) == 0 {
				cx = v[c.ID]
			}
		}
	}
	if !ok || cx == "" {
		p.afficherFormulaire(w, r, s, champs, nil, nil, http.StatusUnprocessableEntity, i18n.T(langue, "box.scripts.error.reread"))
		return
	}
	idExec, err := p.moteur().Lancer(fond(r), scripts.Demande{Slug: inv.Slug, Version: inv.Version, Local: inv.Local, Params: map[string]string{},
		Secrets: map[string]string{}, Connexion: cx, Origine: agentproto.OrigineWeb, Technicien: tech, UtilisateurID: id.UtilisateurID, Identifiant: id.Identifiant})
	if err != nil {
		cle := "box.scripts.error.start"
		if errors.Is(err, scripts.ErrOccupe) {
			cle = "box.scripts.error.busy"
		}
		p.afficherFormulaire(w, r, s, champs, nil, nil, http.StatusUnprocessableEntity, i18n.T(langue, cle))
		return
	}
	if tech {
		p.a.s.Journal(id, "scripts.lancer", inv.Slug+" "+inv.Version)
	}
	p.suivre(idExec, inv, !tech)
	http.Redirect(w, r, adresseFormulaire(s, url.Values{"connexion": {cx}, "relecture": {idExec}}), http.StatusSeeOther)
}

func cleListe(s scripts.Script, champ string) string {
	local := ""
	if s.Local {
		local = "local/"
	}
	return local + s.Slug + "/" + s.Version + "/" + champ
}

// listeScript reads (or rereads, after dureeListe) the list of a source:
// script field: "run.sh --lister <champ>", 10 s at most.
func (p *pageScripts) listeScript(r *http.Request, s scripts.Script, champ string) listeLue {
	k := cleListe(s, champ)
	p.mu.Lock()
	l, ok := p.listes[k]
	p.mu.Unlock()
	if ok && time.Since(l.lue) < dureeListe {
		return l
	}
	l = listeLue{lue: time.Now()}
	valeurs, err := p.moteur().Valeurs(r.Context(), s.Slug, s.Version, champ)
	if err != nil {
		l.erreur = err.Error()
	}
	for _, v := range valeurs {
		var o struct{ Valeur, Libelle, Groupe string }
		var txt string
		switch {
		case json.Unmarshal(v, &txt) == nil:
			o.Valeur, o.Libelle = txt, txt
		case json.Unmarshal(v, &o) == nil && o.Valeur != "":
			if o.Libelle == "" {
				o.Libelle = o.Valeur
			}
		default:
			continue
		}
		l.options = append(l.options, formulaire.Option{Valeur: o.Valeur, Libelle: o.Libelle, Groupe: o.Groupe})
	}
	p.mu.Lock()
	p.listes[k] = l
	p.mu.Unlock()
	return l
}

func (p *pageScripts) oublierListes(s scripts.Script) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, prm := range s.Manifeste.Parametres {
		delete(p.listes, cleListe(s, prm.ID))
	}
}

// afficherFormulaire renders the form, with the posted values (never a
// secret) and the errors per field (formulaire keys).
func (p *pageScripts) afficherFormulaire(w http.ResponseWriter, r *http.Request, s scripts.Script, champs []formulaire.Champ,
	valeurs map[string][]string, erreurs map[string]string, code int, message string) {
	langue := langueDe(r)
	_, tech := identiteDe(r.Context())
	d := donneesFormulaire{Script: s, Client: !tech, Action: "/scripts/lancer/" + s.Slug + "/" + s.Version}
	if s.Local {
		d.Action += "?local=1"
	}
	if d.Lecture = formulaire.LuesSurEquipement(s.Manifeste); d.Lecture {
		d.Connexion = formulaire.ConnexionChoisie(champs, connexionDemandee(r))
		d.RelireAction = strings.Replace(d.Action, "/scripts/lancer/", "/scripts/relire/", 1)
		if x := r.URL.Query().Get("relecture"); agentproto.IDExecutionValide(x) {
			d.Relecture = x
		}
		_, invOK := p.inventaire(tech)
		d.RelireEquipement = invOK && d.Connexion != "" && slices.ContainsFunc(champs, func(c formulaire.Champ) bool { return c.Relire })
	}
	for _, c := range champs {
		v := champVue{Champ: c}
		if c.ID == formulaire.ChampConnexion && valeurs == nil && d.Connexion != "" {
			v.Valeurs = []string{d.Connexion}
			if !slices.ContainsFunc(c.Options, func(o formulaire.Option) bool { return o.Valeur == d.Connexion }) {
				v.Saisie = d.Connexion
			}
		}
		switch c.ID {
		case formulaire.ChampConnexion:
			v.Libelle = i18n.T(langue, "box.scripts.field.connection")
		case formulaire.ChampDestination:
			v.Libelle = i18n.T(langue, "box.scripts.field.destination")
		}
		if valeurs != nil && c.Type != "mot_de_passe" && c.Type != "identifiant" {
			v.Valeurs = valeurs[c.ID]
			if v.Valeurs == nil {
				v.Valeurs = []string{}
			}
			if c.Libre && len(v.Valeurs) == 1 && !slices.ContainsFunc(c.Options, func(o formulaire.Option) bool { return o.Valeur == v.Valeurs[0] }) {
				v.Saisie = v.Valeurs[0]
			}
		}
		if e, ok := erreurs[c.ID]; ok {
			v.Erreur = i18n.T(langue, prefixeErreurs+e)
		}
		if c.Source == "script" {
			d.Relire = true
			v.ListeErr = p.listeScript(r, s, c.ID).erreur
		}
		for _, o := range c.Options {
			if n := len(v.Groupes); n == 0 || v.Groupes[n-1].Nom != o.Groupe {
				v.Groupes = append(v.Groupes, groupeVue{Nom: o.Groupe})
			}
			g := &v.Groupes[len(v.Groupes)-1]
			g.Options = append(g.Options, o)
		}
		d.Champs = append(d.Champs, v)
	}
	p.a.afficher(w, r, "script", Page{Titre: "box.scripts.title", Nav: "scripts", Donnees: d,
		Message: message, Erreur: message != "", Code: code})
}

// valeursPostees returns the posted form; a free input (<champ>__libre)
// replaces the list's choice; the fields of a credential typed by hand
// are not in it.
func valeursPostees(r *http.Request) map[string][]string {
	v := map[string][]string{}
	for k, l := range r.PostForm {
		if !strings.Contains(k, "__") {
			v[k] = l
		}
	}
	for k, l := range r.PostForm {
		if champ, ok := strings.CutSuffix(k, "__libre"); ok && len(l) == 1 && strings.TrimSpace(l[0]) != "" {
			v[champ] = []string{l[0]}
		}
	}
	return v
}

// lancer validates the form and starts the script; nothing goes out at
// the slightest error. The secrets (mot_de_passe, typed credential) only
// live for the duration of the request.
func (p *pageScripts) lancer(w http.ResponseWriter, r *http.Request) {
	s, ok := p.scriptDemande(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		mauvaiseRequete(w, r, err)
		return
	}
	id, tech := identiteDe(r.Context())
	champs := p.champs(r, s, tech)
	valeurs := valeursPostees(r)
	// A credential is validated separately: typed by hand, no list.
	aValider := slices.Clone(champs)
	for i, c := range aValider {
		if c.Type == "identifiant" {
			aValider[i] = formulaire.Champ{ID: c.ID, Type: "texte", VisibleSi: c.VisibleSi}
			delete(valeurs, c.ID)
		}
	}
	ok2, erreurs := formulaire.Valider(aValider, valeurs)
	if erreurs == nil {
		erreurs = map[string]string{}
	}
	secrets := map[string]string{}
	defer clear(secrets)
	visibles := formulaire.Visibles(champs, valeurs)
	for _, c := range champs {
		if c.Type != "identifiant" || !visibles[c.ID] {
			continue
		}
		for _, k := range champsIdentifiant {
			if x := r.PostFormValue(c.ID + k.Suffixe); x != "" {
				secrets[agentproto.VariableIdentifiant(c.ID, k.Variable)] = x
			}
		}
		if c.Requis && secrets[agentproto.VariableIdentifiant(c.ID, "USER")] == "" {
			erreurs[c.ID] = formulaire.ErreurRequis
		}
	}
	if len(erreurs) > 0 {
		p.afficherFormulaire(w, r, s, champs, formulaire.AReafficher(champs, valeurs), erreurs,
			http.StatusUnprocessableEntity, i18n.T(langueDe(r), "box.scripts.error.form"))
		return
	}
	d := scripts.Demande{Slug: s.Slug, Version: s.Version, Local: s.Local, Params: map[string]string{}, Secrets: secrets,
		Origine: agentproto.OrigineWeb, Technicien: tech, UtilisateurID: id.UtilisateurID, Identifiant: id.Identifiant}
	for _, c := range champs {
		v, present := ok2[c.ID]
		switch {
		case !present || c.Type == "identifiant":
		case c.ID == formulaire.ChampConnexion:
			d.Connexion = v
		case c.ID == formulaire.ChampDestination:
			if v != destinationAucune {
				d.Destination = v
			}
		case c.Type == "mot_de_passe":
			if v != "" {
				secrets[agentproto.VariableParam(c.ID)] = v
			}
		default:
			d.Params[c.ID] = v
		}
	}
	// Client mode: no choice, the site's folder (filed by the hub).
	if !tech && s.Manifeste.Depose {
		d.Destination = agentproto.DestinationSite
	}
	idExec, err := p.moteur().Lancer(fond(r), d)
	if err != nil {
		cle := "box.scripts.error.start"
		switch {
		case errors.Is(err, scripts.ErrOccupe):
			cle = "box.scripts.error.busy"
		case errors.Is(err, scripts.ErrRefuse):
			http.NotFound(w, r)
			return
		}
		p.afficherFormulaire(w, r, s, champs, formulaire.AReafficher(champs, valeurs), nil, http.StatusUnprocessableEntity,
			i18n.T(langueDe(r), cle))
		return
	}
	if tech {
		p.a.s.Journal(id, "scripts.lancer", s.Slug+" "+s.Version)
	}
	p.suivre(idExec, s, !tech)
	http.Redirect(w, r, "/scripts/execution/"+idExec, http.StatusSeeOther)
}
