package menu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Scripts du boîtier dans le menu SSH : le formulaire du manifeste en
// texte (listes numérotées, secrets saisis sans écho), sortie en direct,
// dernières exécutions, dépôt d'un script local copié par scp dans
// echange/, clés de publication en attente de confiance. Tâche 9 du
// jalon 5.

// destinationAucune : « exécution seulement » (agentproto.LireDestination
// "") ; une valeur vide prendrait la destination par défaut.
const destinationAucune = "aucune"

// prefixeErreurs : les erreurs du formulaire (formulaire.Erreur…) sont
// traduites sous menu.scripts.form.error.*.
const prefixeErreurs = "menu.scripts."

// masque remplace un secret à l'écran.
const masque = "••••"

// scripts est l'entrée « Scripts » du menu principal.
func (m *menu) scripts() {
	titre := i18n.T(m.langue, "menu.scripts")
	for {
		mt := m.svc.Scripts()
		liste := mt.Lister(true)
		cles := mt.ClesEnAttente()
		var info []string
		if len(liste) == 0 {
			info = append(info, i18n.T(m.langue, "menu.scripts.none"))
		}
		if len(cles) > 0 {
			info = append(info, m.st.pastille(tonAttention)+" "+i18n.TN(m.langue, "menu.scripts.keys.pending", len(cles)))
		}
		var lances []entree
		for _, s := range liste {
			n := s.Nom
			if s.Local {
				n += " · " + i18n.T(m.langue, "menu.scripts.local")
			}
			lances = append(lances, entree{nom: n, repere: []fragment{{texte: s.Version}}})
		}
		type action struct {
			cle string
			f   func()
		}
		actions := []action{{"menu.scripts.history", m.historiqueScripts}, {"menu.scripts.deposit", m.deposerScript}}
		if len(cles) > 0 {
			actions = append(actions, action{"menu.scripts.keys", m.clesEnAttente})
		}
		actions = append(actions, action{"menu.scripts.help", m.aideScripts})
		var autres []entree
		for _, a := range actions {
			e := entree{nom: i18n.T(m.langue, a.cle)}
			if a.cle == "menu.scripts.keys" {
				e.repere = []fragment{{fmt.Sprint(len(cles)), tonAttention}}
			}
			autres = append(autres, e)
		}
		i, ok := m.choisirVue(vue{titre: titre, info: info, groupes: []groupe{{entrees: lances}, {entrees: autres}}, retour: i18n.T(m.langue, "menu.back")})
		if !ok {
			return
		}
		if i < len(liste) {
			m.lancerScript(liste[i])
		} else {
			actions[i-len(liste)].f()
		}
		if m.l.fin && len(m.l.reste) == 0 {
			return
		}
	}
}

// contexte : ports et interfaces réseau du boîtier, équipements vus (voisins, passerelle,
// hôtes du dernier scan) en SSH, listes lues sur le script, destinations
// hors ligne. Aucun identifiant : pas de coffre sur le boîtier.
func (m *menu) contexte(s scripts.Script) formulaire.Contexte {
	e := m.svc.Etat()
	c := formulaire.Contexte{ModeTechnicien: true, Listes: map[string][]formulaire.Option{}}
	for _, i := range e.Reseau.Interfaces {
		c.InterfacesBoitier = append(c.InterfacesBoitier, formulaire.OptionInterface(i.Nom, i.Adresses))
	}
	for _, p := range e.Ports {
		lib := p.ID
		if p.Nom != "" {
			lib += " · " + p.Nom
		}
		c.Ports = append(c.Ports, formulaire.Option{Valeur: p.ID, Libelle: lib})
	}
	vus := map[string]bool{}
	ajouter := func(adresse, nom string) {
		if adresse == "" || vus[adresse] {
			return
		}
		vus[adresse] = true
		lib := "SSH " + adresse
		if nom != "" {
			lib += " · " + nom
		}
		c.Connexions = append(c.Connexions, formulaire.Option{Valeur: "ssh:" + adresse, Libelle: lib})
	}
	for _, v := range e.Reseau.Voisins {
		ajouter(v.Adresse, v.Nom)
	}
	if e.Reseau.Voisin != nil {
		ajouter(e.Reseau.Voisin.Adresse, e.Reseau.Voisin.Nom)
	}
	ajouter(e.Reseau.Passerelle, i18n.T(m.langue, "menu.network.gateway"))
	if o := m.svc.Outils(); o != nil {
		var dernier *outils.Resultat
		resultats := o.Liste()
		for i, r := range resultats {
			if r.Type == "scan" && (dernier == nil || r.Debut > dernier.Debut) {
				dernier = &resultats[i]
			}
		}
		if dernier != nil {
			for _, h := range dernier.Hotes {
				ajouter(h.IP, h.Nom)
			}
		}
	}
	c.Destinations = []formulaire.Option{
		{Valeur: agentproto.DestinationSite, Libelle: i18n.T(m.langue, "menu.scripts.destination.site")},
		{Valeur: agentproto.DestinationBibliotheque, Libelle: i18n.T(m.langue, "menu.scripts.destination.library")},
		{Valeur: destinationAucune, Libelle: i18n.T(m.langue, "menu.scripts.destination.none")},
	}
	c.DestinationDefaut = agentproto.DestinationSite
	for _, p := range s.Manifeste.Parametres {
		if p.Source == "script" {
			c.Listes[p.ID] = m.listeScript(s, p.ID)
		}
	}
	return c
}

// listeScript lit la liste d'un champ source: script (--lister, 10 s au
// plus) ; une erreur laisse la liste vide.
func (m *menu) listeScript(s scripts.Script, champ string) []formulaire.Option {
	valeurs, err := m.svc.Scripts().Valeurs(context.Background(), s.Slug, s.Version, champ)
	if err != nil {
		return nil
	}
	var l []formulaire.Option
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
		l = append(l, formulaire.Option{Valeur: o.Valeur, Libelle: o.Libelle, Groupe: o.Groupe})
	}
	return l
}

// libelle rend le libellé d'un champ (traduit pour ceux de Relais).
func (m *menu) libelle(c formulaire.Champ) string {
	switch c.ID {
	case formulaire.ChampConnexion:
		return i18n.T(m.langue, "menu.scripts.field.connection")
	case formulaire.ChampDestination:
		return i18n.T(m.langue, "menu.scripts.field.destination")
	}
	return c.Libelle
}

// estListe dit si le champ se choisit dans une liste numérotée.
func estListe(c formulaire.Champ) bool {
	switch c.Type {
	case "choix", "fichier", "port_console", formulaire.TypeConnexion, formulaire.TypeDestination:
		return true
	}
	return c.Source != ""
}

// erreurChamp valide la saisie d'un champ seul ; rend l'erreur traduite.
func (m *menu) erreurChamp(c formulaire.Champ, vals []string) string {
	c.VisibleSi = nil
	_, errs := formulaire.Valider([]formulaire.Champ{c}, map[string][]string{c.ID: vals})
	if e, ok := errs[c.ID]; ok {
		return i18n.T(m.langue, prefixeErreurs+e)
	}
	return ""
}

// lancerScript remplit le formulaire de s champ par champ, le fait
// confirmer, lance et suit l'exécution. Les secrets (mot_de_passe,
// identifiant) ne vivent que le temps du lancement.
func (m *menu) lancerScript(s scripts.Script) {
	titre := i18n.T(m.langue, "menu.scripts") + " › " + s.Nom
	cf := m.contexte(s)
	champs := formulaire.Construire(s.Manifeste, cf)
	valeurs := map[string][]string{}
	secrets := map[string]string{}
	defer clear(secrets)
	for i := 0; i < len(champs); i++ {
		c := champs[i]
		if !formulaire.Visibles(champs, valeurs)[c.ID] {
			continue
		}
		if !m.demanderChamp(titre, c, valeurs, secrets) {
			return
		}
		// Connexion choisie (demandée d'abord) : les interfaces et VLAN
		// de sa dernière lecture d'inventaire gardée par le boîtier.
		if c.ID == formulaire.ChampConnexion && formulaire.LuesSurEquipement(s.Manifeste) && len(valeurs[c.ID]) > 0 {
			scripts.ListesLues(m.svc.Scripts(), s.Manifeste, &cf, valeurs[c.ID][0])
			champs = formulaire.Construire(s.Manifeste, cf)
		}
	}
	// Les secrets se valident à la saisie : hors de la validation finale.
	aValider := slices.Clone(champs)
	for i, c := range aValider {
		if c.Type == "identifiant" || c.Type == "mot_de_passe" {
			aValider[i] = formulaire.Champ{ID: c.ID, Type: "texte", VisibleSi: c.VisibleSi}
		}
	}
	ok, erreurs := formulaire.Valider(aValider, valeurs)
	if len(erreurs) > 0 {
		var l []string
		for _, c := range champs {
			if e, ko := erreurs[c.ID]; ko {
				l = append(l, m.libelle(c)+" : "+i18n.T(m.langue, prefixeErreurs+e))
			}
		}
		m.message(titre, l...)
		return
	}
	d := scripts.Demande{Slug: s.Slug, Version: s.Version, Local: s.Local, Params: map[string]string{}, Secrets: secrets,
		Origine: agentproto.OrigineSSH, Technicien: true, UtilisateurID: m.id.UtilisateurID, Identifiant: m.id.Identifiant}
	var resume [][]string
	visibles := formulaire.Visibles(champs, valeurs)
	for _, c := range champs {
		v, present := ok[c.ID]
		switch {
		case !visibles[c.ID]:
			continue
		case c.Type == "identifiant":
			if u := secrets[agentproto.VariableIdentifiant(c.ID, "USER")]; u != "" {
				resume = append(resume, []string{m.libelle(c), u + " / " + masque})
			}
			continue
		case c.Type == "mot_de_passe":
			if secrets[agentproto.VariableParam(c.ID)] != "" {
				resume = append(resume, []string{m.libelle(c), masque})
			}
			continue
		case !present:
			continue
		case c.ID == formulaire.ChampConnexion:
			d.Connexion = v
		case c.ID == formulaire.ChampDestination:
			if v != destinationAucune {
				d.Destination = v
			}
		default:
			d.Params[c.ID] = v
		}
		resume = append(resume, []string{m.libelle(c), m.libelleValeur(c, v)})
	}
	if _, ok := m.choisir(titre, tableau(resume, 0), []string{i18n.T(m.langue, "menu.scripts.run")}, i18n.T(m.langue, "menu.back")); !ok {
		return
	}
	id, err := m.svc.Scripts().Lancer(context.Background(), d)
	clear(secrets)
	if err != nil {
		if errors.Is(err, scripts.ErrOccupe) {
			m.signaler(titre, tonErreur, i18n.T(m.langue, "menu.scripts.busy"))
			return
		}
		m.echec(titre, err)
		return
	}
	m.svc.Journal(m.id, "scripts.lancer", s.Slug+" "+s.Version)
	m.suivreScript(titre, s, id)
}

// libelleValeur rend le libellé de la valeur v d'un champ à liste.
func (m *menu) libelleValeur(c formulaire.Champ, v string) string {
	for _, o := range c.Options {
		if o.Valeur == v {
			return o.Libelle
		}
	}
	if c.Type == "case" {
		if v == "true" {
			return i18n.T(m.langue, "menu.scripts.yes")
		}
		return i18n.T(m.langue, "menu.scripts.no")
	}
	return v
}

// demanderChamp saisit un champ jusqu'à une valeur valide ; faux si
// abandonné. Les secrets vont dans secrets, jamais dans valeurs.
func (m *menu) demanderChamp(titre string, c formulaire.Champ, valeurs map[string][]string, secrets map[string]string) bool {
	info := []string{m.libelle(c)}
	if c.Requis {
		info[0] += " *"
	}
	if c.Aide != "" {
		info = append(info, c.Aide)
	}
	if formulaire.LueSurEquipement(c.Source) {
		if c.LuLe.IsZero() {
			info = append(info, i18n.T(m.langue, "menu.scripts.list.never_read"))
		} else {
			info = append(info, i18n.T(m.langue, "menu.scripts.list.read_at", c.LuLe.Format("02/01 15:04")))
		}
	}
	switch {
	case c.Type == "identifiant":
		m.page(titre, append(info, i18n.T(m.langue, "menu.scripts.credential.typed"), ""))
		for {
			u, ok := m.saisir(i18n.T(m.langue, "menu.scripts.credential.user"))
			if !ok {
				return false
			}
			if u == "" && c.Requis {
				m.e.ligne(i18n.T(m.langue, prefixeErreurs+formulaire.ErreurRequis))
				continue
			}
			p, ok := m.saisirMasque(i18n.T(m.langue, "menu.scripts.credential.password"))
			if !ok {
				return false
			}
			en, ok := m.saisirMasque(i18n.T(m.langue, "menu.scripts.credential.enable"))
			if !ok {
				return false
			}
			for k, v := range map[string]string{"USER": u, "PASS": p, "ENABLE": en} {
				if v != "" {
					secrets[agentproto.VariableIdentifiant(c.ID, k)] = v
				}
			}
			return true
		}
	case c.Type == "mot_de_passe":
		m.page(titre, info)
		for {
			v, ok := m.saisirMasque(m.libelle(c))
			if !ok {
				return false
			}
			if v == "" && c.Requis {
				m.e.ligne(i18n.T(m.langue, prefixeErreurs+formulaire.ErreurRequis))
				continue
			}
			if v != "" {
				secrets[agentproto.VariableParam(c.ID)] = v
			}
			return true
		}
	case c.Type == "case":
		oui, non := i18n.T(m.langue, "menu.scripts.yes"), i18n.T(m.langue, "menu.scripts.no")
		i, ok := m.choisir(titre, info, []string{oui, non}, i18n.T(m.langue, "menu.back"))
		if !ok {
			return false
		}
		valeurs[c.ID] = []string{fmt.Sprint(i == 0)}
		return true
	case estListe(c):
		return m.demanderListe(titre, c, info, valeurs)
	}
	m.page(titre, info)
	invite := m.libelle(c)
	if d, ok := c.Defaut.(string); ok && d != "" {
		invite += " [" + d + "]"
	}
	for {
		v, ok := m.saisir(invite)
		if !ok {
			return false
		}
		vals := []string{v}
		if c.Multiple {
			vals = strings.Fields(v)
		}
		if e := m.erreurChamp(c, vals); e != "" {
			m.e.ligne(e)
			continue
		}
		valeurs[c.ID] = vals
		return true
	}
}

// demanderListe : liste numérotée, « — » pour un champ facultatif
// (« Toutes » pour une interface du boîtier), et
// une saisie libre si le champ la permet. Une seule option imposée est
// prise sans rien demander (port console unique).
func (m *menu) demanderListe(titre string, c formulaire.Champ, info []string, valeurs map[string][]string) bool {
	if len(c.Options) == 1 && c.Requis && !c.Libre {
		valeurs[c.ID] = []string{c.Options[0].Valeur}
		return true
	}
	var noms, vals []string
	if !c.Requis {
		vide := "—"
		if c.Source == formulaire.SourceBoitier {
			vide = i18n.T(m.langue, "menu.scripts.all_interfaces")
		}
		noms, vals = append(noms, vide), append(vals, "")
	}
	for _, o := range c.Options {
		lib := o.Libelle
		if o.Groupe != "" {
			lib = o.Groupe + " · " + lib
		}
		noms, vals = append(noms, lib), append(vals, o.Valeur)
	}
	libre := -1
	if c.Libre {
		libre = len(noms)
		cle := "menu.scripts.field.typed"
		if c.Type == formulaire.TypeConnexion {
			cle = "menu.scripts.field.address"
		}
		noms = append(noms, i18n.T(m.langue, cle))
	}
	var erreur string
	for {
		inf := info
		if erreur != "" {
			inf = append(slices.Clone(info), erreur)
		}
		if len(noms) == 0 {
			m.message(titre, append(inf, i18n.T(m.langue, prefixeErreurs+formulaire.ErreurListeVide))...)
			return false
		}
		i, ok := m.choisir(titre, inf, noms, i18n.T(m.langue, "menu.back"))
		if !ok {
			return false
		}
		v := ""
		if i == libre {
			placeholder := ""
			if c.Type == formulaire.TypeConnexion {
				placeholder = " (ssh:192.0.2.1)"
			}
			if v, ok = m.saisir(m.libelle(c) + placeholder); !ok {
				return false
			}
		} else {
			v = vals[i]
		}
		var x []string
		if v != "" {
			x = []string{v}
		}
		if erreur = m.erreurChamp(c, x); erreur != "" {
			continue
		}
		valeurs[c.ID] = x
		return true
	}
}

// ligneEtape rend une étape comme la page de suivi du hub : ✓ faite,
// pastille orange en cours, ✗ en échec, ○ à venir ; puis son message.
func (m *menu) ligneEtape(s scripts.Script, e agentproto.ExecutionEtat) string {
	lib := i18n.T(m.langue, "menu.scripts.step", e.Etape)
	if e.Etape >= 1 && e.Etape <= len(s.Manifeste.Etapes) {
		lib = s.Manifeste.Etapes[e.Etape-1]
	}
	st := statut(e.Statut)
	signe := map[string]string{agentproto.StatutOK: m.st.teinte(tonOK, "✓"), agentproto.StatutKO: m.st.teinte(tonErreur, "✗"),
		agentproto.StatutEnCours: m.st.teinte(tonAttention, "●"), "attente": m.st.teinte(tonAttenue, "○")}[st]
	l := fmt.Sprintf("%s %d. %s", signe, e.Etape, lib)
	if st != agentproto.StatutOK {
		l += " · " + i18n.T(m.langue, "menu.scripts.status."+st)
	}
	if e.Message != "" {
		l += " · " + e.Message
	}
	return l
}

// statut rend un statut connu, "attente" sinon.
func statut(s string) string {
	switch s {
	case agentproto.StatutOK, agentproto.StatutKO, agentproto.StatutEnCours:
		return s
	}
	return "attente"
}

// tonFin rend le ton du bilan d'une exécution.
func tonFin(code int) ton {
	switch code {
	case 0:
		return tonOK
	case agentproto.CodeAnnulee:
		return tonAttention
	}
	return tonErreur
}

// lignesFin rend le bilan d'une exécution.
func (m *menu) lignesFin(code int, derniereErreur string) []string {
	switch code {
	case 0:
		return []string{i18n.T(m.langue, "menu.scripts.state.ok")}
	case agentproto.CodeAnnulee:
		return []string{i18n.T(m.langue, "menu.scripts.state.cancelled")}
	case agentproto.CodeDureeMax:
		// La dernière ligne du script tué (« Terminated ») n'est pas un motif.
		return []string{i18n.T(m.langue, "menu.scripts.state.max_duration")}
	}
	l := []string{i18n.T(m.langue, "menu.scripts.state.failed", code)}
	if derniereErreur != "" {
		l = append(l, derniereErreur)
	}
	return l
}

// suivreScript affiche étapes et sortie (masquée par le moteur) au fil de
// l'eau ; « q », Ctrl-C ou la fin de l'entrée annulent l'exécution. Le
// résultat reste jusqu'à exit, parcourable par « p ».
func (m *menu) suivreScript(titre string, s scripts.Script, id string) {
	etapes, lignes, fin, err := m.svc.Scripts().Suivre(id)
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.page(titre, []string{m.st.teinte(tonAttenue, i18n.T(m.langue, "menu.scripts.stop")), ""})
	var vus []string
	annule := false
	annuler := func() {
		if !annule {
			annule = true
			m.svc.Scripts().Annuler(id)
		}
	}
	for etapes != nil || lignes != nil {
		if t, ok := m.l.disponible(); ok && !(annule && m.l.fin) {
			if t.Code == toucheAnnuler || t.Code == toucheFin || (t.Code == toucheCaractere && (t.Rune == 'q' || t.Rune == 'Q')) {
				annuler()
			}
			continue
		}
		var attente <-chan morceau
		if !annule && !m.l.fin {
			attente = m.l.demander()
		}
		var l string
		select {
		case e, ok := <-etapes:
			if !ok {
				etapes = nil
				continue
			}
			l = m.ligneEtape(s, e)
		case x, ok := <-lignes:
			if !ok {
				lignes = nil
				continue
			}
			l = x
		case x := <-attente:
			m.l.recevoir(x)
			continue
		}
		m.e.ligne(l)
		vus = append(vus, l)
	}
	f := fin()
	bilan := append([]string{""}, m.lignesFin(f.Code, f.DerniereErreur)...)
	bilan[1] = m.st.pastille(tonFin(f.Code)) + " " + bilan[1]
	for _, l := range bilan {
		m.e.ligne(l)
	}
	m.attendreSortie(titre, append(vus, bilan...))
}

// historiqueScripts : dernières exécutions du boîtier, puis le détail de
// l'une (étapes, dernières lignes gardées, bilan).
func (m *menu) historiqueScripts() {
	titre := i18n.T(m.langue, "menu.scripts.history")
	h := m.svc.Scripts().Historique()
	slices.Reverse(h)
	if len(h) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.scripts.history.none"))
		return
	}
	noms := map[string]scripts.Script{}
	for _, s := range m.svc.Scripts().Lister(true) {
		noms[s.Slug+"\x00"+s.Version] = s
	}
	var rangs [][]string
	for _, e := range h {
		nom := e.Slug
		if s, ok := noms[e.Slug+"\x00"+e.Version]; ok {
			nom = s.Nom
		}
		rangs = append(rangs, []string{nom, time.Unix(e.Debut, 0).Format("2006-01-02 15:04"), e.Technicien})
	}
	var entrees []entree
	for j, l := range tableau(rangs, 0) {
		entrees = append(entrees, entree{nom: l, repere: []fragment{{m.lignesFin(h[j].Code, "")[0], tonFin(h[j].Code)}}})
	}
	i, ok := m.choisirVue(vue{titre: titre, groupes: []groupe{{entrees: entrees}}, retour: i18n.T(m.langue, "menu.back")})
	if !ok {
		return
	}
	e := h[i]
	s := noms[e.Slug+"\x00"+e.Version]
	var l []string
	for _, x := range e.Etapes {
		l = append(l, m.ligneEtape(s, x))
	}
	l = append(l, "")
	l = append(l, e.Lignes...)
	l = append(l, "")
	fin := m.lignesFin(e.Code, e.DerniereErreur)
	fin[0] = m.st.pastille(tonFin(e.Code)) + " " + fin[0]
	l = append(l, fin...)
	sous := titre + " › " + rangs[i][0]
	m.page(sous, m.plierTout(l))
	m.e.ligne("")
	m.attendreSortie(sous, l)
}

// deposerScript dépose comme script local une archive .zip copiée par
// scp dans echange/.
func (m *menu) deposerScript() {
	titre := i18n.T(m.langue, "menu.scripts.deposit")
	fs, err := m.svc.Fichiers("echange")
	if err != nil {
		m.echec(titre, err)
		return
	}
	var zips []string
	for _, f := range fs {
		if strings.HasSuffix(strings.ToLower(f.Nom), ".zip") {
			zips = append(zips, f.Nom)
		}
	}
	if len(zips) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.scripts.deposit.none"), m.commandeSCP())
		return
	}
	i, ok := m.choisir(titre, []string{i18n.T(m.langue, "menu.scripts.deposit.choose")}, zips, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	rc, _, err := m.svc.OuvrirFichier("echange", zips[i])
	if err != nil {
		m.echec(titre, err)
		return
	}
	defer rc.Close()
	s, err := m.svc.Scripts().DeposerLocal(m.id.Identifiant, rc)
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.svc.Journal(m.id, "scripts.deposer", s.Slug+" "+s.Version)
	m.signaler(titre, tonOK, i18n.T(m.langue, "menu.scripts.deposit.done", s.Slug, s.Version))
}

// commandeSCP rend la commande qui copie un script dans echange/.
func (m *menu) commandeSCP() string {
	adresse := m.nom()
	if a := m.svc.Etat().Reseau.Adresses; len(a) > 0 {
		adresse, _, _ = strings.Cut(a[0], "/")
	}
	return "  scp script.zip tech@" + adresse + ":echange/"
}

// aideScripts documente le dépôt d'un script local.
func (m *menu) aideScripts() {
	m.message(i18n.T(m.langue, "menu.scripts.help"),
		i18n.T(m.langue, "menu.scripts.help.local"),
		"",
		i18n.T(m.langue, "menu.scripts.help.scp"),
		m.commandeSCP(),
		i18n.T(m.langue, "menu.scripts.help.deposit"),
		"  relais-agent script deposer echange/script.zip",
		"",
		i18n.T(m.langue, "menu.scripts.help.keys"))
}

// clesEnAttente : une clé de publication refusée, montrée avec son
// empreinte pour comparaison avec le hub, puis acceptée.
func (m *menu) clesEnAttente() {
	titre := i18n.T(m.langue, "menu.scripts.keys")
	cles := m.svc.Scripts().ClesEnAttente()
	if len(cles) == 0 {
		m.message(titre, i18n.T(m.langue, "menu.scripts.keys.none"))
		return
	}
	var options []string
	for _, c := range cles {
		options = append(options, c.Empreinte)
	}
	i, ok := m.choisir(titre, []string{i18n.T(m.langue, "menu.scripts.keys.help")}, options, i18n.T(m.langue, "menu.back"))
	if !ok {
		return
	}
	c := cles[i]
	info := []string{
		i18n.T(m.langue, "menu.scripts.keys.fingerprint") + " : " + c.Empreinte,
		i18n.T(m.langue, "menu.scripts.keys.id") + " : " + c.ID,
	}
	if c.Recue != 0 {
		info = append(info, i18n.T(m.langue, "menu.scripts.keys.received")+" : "+time.Unix(c.Recue, 0).Format("2006-01-02 15:04"))
	}
	info = append(info, "", i18n.T(m.langue, "menu.scripts.keys.help"))
	if _, ok := m.choisir(titre, info, []string{i18n.T(m.langue, "menu.scripts.keys.accept")}, i18n.T(m.langue, "menu.back")); !ok {
		return
	}
	err := m.svc.Scripts().AccepterCle(m.id.Identifiant, c.Empreinte)
	if err == nil {
		m.svc.Journal(m.id, "scripts.accepter_cle", c.Empreinte)
	}
	if err != nil {
		m.echec(titre, err)
		return
	}
	m.message(titre, m.st.pastille(tonOK)+" "+i18n.T(m.langue, "menu.scripts.keys.accepted"), "  sudo relais-agent maj accepter "+c.Empreinte)
}
