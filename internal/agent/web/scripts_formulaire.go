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

// Formulaire de lancement d'un script sur la page locale : celui du hub
// (formulaire.Construire), sans coffre. Hors du hub, un paramètre
// identifiant se saisit à la main (utilisateur, mot de passe masqué,
// enable masqué) dans des champs <id>__user, <id>__pass, <id>__enable ;
// les valeurs partent dans les secrets de la demande et ne sont ni
// réaffichées ni gardées.

// Champs d'un identifiant saisi à la main, et variable de chacun
// (agentproto.VariableIdentifiant).
var champsIdentifiant = []struct{ Suffixe, Variable string }{
	{"__user", "USER"}, {"__pass", "PASS"}, {"__enable", "ENABLE"},
}

// destinationAucune : « exécution seulement » dans le formulaire ; une
// valeur vide prendrait la destination par défaut.
const destinationAucune = "aucune"

// prefixeErreurs : les erreurs du formulaire (clés formulaire.Erreur…)
// sont traduites sous box.scripts.form.error.*.
const prefixeErreurs = "box.scripts."

// listeLue est une liste source: script lue sur le script (--lister).
type listeLue struct {
	options []formulaire.Option
	erreur  string
	lue     time.Time
}

// groupeVue regroupe des choix d'une liste à l'affichage.
type groupeVue struct {
	Nom     string
	Options []formulaire.Option
}

// champVue est un champ prêt à rendre.
type champVue struct {
	formulaire.Champ
	Groupes  []groupeVue
	Valeurs  []string // valeurs postées, réaffichées (jamais un secret)
	Saisie   string   // saisie libre réaffichée
	Erreur   string   // traduite
	ListeErr string   // lecture d'une liste source: script
}

// Choisi dit si la valeur v est choisie (postée, sinon par défaut).
func (c champVue) Choisi(v string) bool {
	if c.Valeurs != nil {
		return slices.Contains(c.Valeurs, v)
	}
	return c.Defaut != nil && fmt.Sprint(c.Defaut) == v
}

// Valeur rend la valeur réaffichée, sinon le défaut.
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

// Coche dit si une case est cochée.
func (c champVue) Coche() bool {
	if c.Valeurs != nil {
		return len(c.Valeurs) > 0 && c.Valeurs[0] == "true"
	}
	b, _ := c.Defaut.(bool)
	return b
}

// EstListe dit si le champ se rend en liste.
func (c champVue) EstListe() bool {
	switch c.Type {
	case "choix", "fichier", "port_console", formulaire.TypeConnexion:
		return true
	}
	return c.Source != ""
}

// TypeSaisie rend le type HTML d'un champ simple.
func (c champVue) TypeSaisie() string {
	switch c.Type {
	case "nombre", "vlan":
		return "number"
	case "mot_de_passe":
		return "password"
	}
	return "text"
}

// donneesFormulaire : page d'un script.
type donneesFormulaire struct {
	Script scripts.Script
	Client bool
	Champs []champVue
	Action string
	Relire bool // une liste source: script peut être relue
	// Lecture : des listes sont lues sur l'équipement de la connexion
	// (data-lecture) ; Connexion : celle-ci ; RelireEquipement : une liste
	// est absente ou trop ancienne et l'inventaire peut se relancer ;
	// RelireAction : où le poster ; Relecture : exécution lancée.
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

// champs construit le formulaire de s.
func (p *pageScripts) champs(r *http.Request, s scripts.Script, technicien bool) []formulaire.Champ {
	return formulaire.Construire(s.Manifeste, p.contexte(r, s, technicien))
}

// contexte : ports et interfaces réseau du boîtier, équipements vus
// (voisins, passerelle, hôtes du dernier scan) joignables en SSH, listes
// lues sur le script ;
// destinations hors ligne (site, bibliothèque, exécution seulement) en
// technicien. Aucun identifiant : pas de coffre sur le boîtier.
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
	// Interfaces et VLAN : la dernière lecture d'inventaire gardée par le
	// boîtier pour la connexion choisie (ou la seule proposée), hub ou pas.
	if formulaire.LuesSurEquipement(s.Manifeste) {
		cx := formulaire.ConnexionChoisie(formulaire.Construire(s.Manifeste, c), connexionDemandee(r))
		scripts.ListesLues(p.moteur(), s.Manifeste, &c, cx)
	}
	return c
}

// connexionDemandee rend la connexion du formulaire : postée (saisie
// libre d'abord), sinon ?connexion= ; "" : aucune.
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

// inventaire rend le script d'inventaire que le mode permet de lancer.
func (p *pageScripts) inventaire(technicien bool) (scripts.Script, bool) {
	var l []scripts.Script
	for _, s := range p.moteur().Lister(technicien) {
		if technicien || permisEnModeClient(s) {
			l = append(l, s)
		}
	}
	return scripts.Inventaire(l)
}

// adresseFormulaire rend la page du formulaire de s, avec q.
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

// relire relance l'inventaire (script du rôle, permis dans le mode) sur la
// connexion du formulaire de s, dont une liste est absente ou trop
// ancienne, puis revient au formulaire avec un lien vers la relecture.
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

// listeScript lit (ou relit, passé dureeListe) la liste d'un champ
// source: script : « run.sh --lister <champ> », 10 s au plus.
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

// afficherFormulaire rend le formulaire, avec les valeurs postées
// (jamais un secret) et les erreurs par champ (clés formulaire).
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

// valeursPostees rend le formulaire posté ; une saisie libre
// (<champ>__libre) remplace le choix de la liste ; les champs d'un
// identifiant saisi à la main n'y sont pas.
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

// lancer valide le formulaire et lance le script ; rien ne part à la
// moindre erreur. Les secrets (mot_de_passe, identifiant saisi) ne
// vivent que le temps de la requête.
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
	// Un identifiant se valide à part : saisi à la main, pas de liste.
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
	// Mode client : pas de choix, le dossier du site (rangé par le hub).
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
