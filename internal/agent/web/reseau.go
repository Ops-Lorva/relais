package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Lignes vides ajoutées à l'éditeur pour un nouveau VLAN ou une nouvelle
// route.
const lignesEnPlus = 2

// vitessesProposees : vitesse et duplex forcés, choisis dans une liste.
var vitessesProposees = []string{"10-half", "10-full", "100-half", "100-full", "1000-full"}

func monterReseau(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /reseau", technicien(a.pageReseau))
	mux.HandleFunc("GET /reseau/profil", technicien(a.editeurProfil))
	mux.HandleFunc("POST /reseau/profil", technicien(a.enregistrerProfil))
	mux.HandleFunc("POST /reseau/activer", technicien(a.activerProfilTechnicien))
	mux.HandleFunc("POST /reseau/confirmer", technicien(a.confirmerProfilTechnicien))
	mux.HandleFunc("POST /reseau/wifi", technicien(a.changerWifi))
}

// donneesReseau : page Réseau.
type donneesReseau struct {
	Profils []agentproto.Profil
	Etat    agentproto.ProfilEtat
	Restant int // secondes avant le retour, en essai
	Reseau  agentproto.Reseau
	Wifi    agentproto.EtatWifi
	GereHub bool
}

func (a *appli) pageReseau(w http.ResponseWriter, r *http.Request, id local.Identite) {
	a.afficherReseau(w, r, http.StatusOK, "")
}

func (a *appli) afficherReseau(w http.ResponseWriter, r *http.Request, code int, message string) {
	l, e := a.s.Profils()
	d := donneesReseau{Profils: l.Liste, Etat: e, Reseau: a.s.Etat().Reseau, Wifi: a.s.Wifi()}
	d.GereHub = d.Wifi.Source == "hub"
	if e.Etat == "essai" {
		d.Restant = max(0, int(time.Until(time.Unix(e.Depuis, 0).Add(agent.DelaiRetour)).Seconds()))
	}
	a.afficher(w, r, "reseau", Page{Titre: "box.network.title", Nav: "reseau", Donnees: d, Message: message, Erreur: message != "", Code: code})
}

func (a *appli) activerProfilTechnicien(w http.ResponseWriter, r *http.Request, id local.Identite) {
	nom := r.PostFormValue("nom")
	if err := a.s.ActiverProfil(id, nom); err != nil {
		a.afficherReseau(w, r, http.StatusConflict, i18n.T(langueDe(r), "box.network.error.activate", nom, err.Error()))
		return
	}
	http.Redirect(w, r, "/reseau", http.StatusSeeOther)
}

func (a *appli) confirmerProfilTechnicien(w http.ResponseWriter, r *http.Request, id local.Identite) {
	if err := a.s.ConfirmerProfil(id); err != nil {
		a.afficherReseau(w, r, http.StatusConflict, i18n.T(langueDe(r), "box.network.error.confirm", err.Error()))
		return
	}
	http.Redirect(w, r, "/reseau", http.StatusSeeOther)
}

func (a *appli) changerWifi(w http.ResponseWriter, r *http.Request, id local.Identite) {
	ssid := r.PostFormValue("ssid")
	err := a.s.ChangerWifiLocal(id, ssid, r.PostFormValue("mdp"))
	switch {
	case errors.Is(err, local.ErrGereParLeHub):
		a.afficherReseau(w, r, http.StatusConflict, i18n.T(langueDe(r), "box.network.wifi.managed"))
		return
	case err != nil:
		a.afficherReseau(w, r, http.StatusUnprocessableEntity, i18n.T(langueDe(r), "box.network.error.wifi", err.Error()))
		return
	}
	http.Redirect(w, r, "/reseau", http.StatusSeeOther)
}

// formProfil est l'éditeur de profil : les mêmes champs que sur le hub,
// interfaces et VLAN choisis dans des listes.
type formProfil struct {
	Nom        string
	Existant   bool
	Interfaces []ligneInterface
	VLANs      []ligneVLAN
	Routes     []ligneRoute
	Passerelle ligneRoute // Via : adresse
	DNS        string

	ChoixInterfaces []string // interfaces physiques
	ChoixSorties    []string // physiques et VLAN du profil (passerelle, routes)
	VLANsConnus     []int
	Vitesses        []string
	ModesInterface  []string
	ModesVLAN       []string
}

type ligneInterface struct {
	Nom, Mode, Adresses, MTU, Vitesse string // Mode "absente" : hors du profil
}

type ligneVLAN struct {
	Index                           int
	ID, Parent, Mode, Adresses, MTU string
}

type ligneRoute struct {
	Index                  int
	Reseau, Via, Interface string
}

func (a *appli) editeurProfil(w http.ResponseWriter, r *http.Request, id local.Identite) {
	var p agentproto.Profil
	existant := false
	if nom := r.URL.Query().Get("nom"); nom != "" {
		l, _ := a.s.Profils()
		i := slices.IndexFunc(l.Liste, func(q agentproto.Profil) bool { return q.Nom == nom })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		p, existant = l.Liste[i], true
	}
	a.afficherEditeur(w, r, http.StatusOK, a.formulaire(p, existant), "")
}

func (a *appli) afficherEditeur(w http.ResponseWriter, r *http.Request, code int, f formProfil, message string) {
	titre := "box.network.new"
	if f.Existant {
		titre = "box.network.edit.title"
	}
	a.afficher(w, r, "profil", Page{Titre: titre, Nav: "reseau", Donnees: f, Message: message, Erreur: message != "", Code: code})
}

// formulaire prépare l'éditeur pour p.
func (a *appli) formulaire(p agentproto.Profil, existant bool) formProfil {
	f := formProfil{Nom: p.Nom, Existant: existant, DNS: strings.Join(p.DNS, "\n"),
		VLANsConnus: a.s.VLANs(), Vitesses: vitessesProposees,
		ModesInterface: []string{"absente", "dhcp", "fixe", "aucun"}, ModesVLAN: []string{"dhcp", "fixe", "aucun"}}
	f.ChoixInterfaces = a.s.Interfaces()
	for _, i := range p.Interfaces {
		if !slices.Contains(f.ChoixInterfaces, i.Nom) {
			f.ChoixInterfaces = append(f.ChoixInterfaces, i.Nom)
		}
	}
	f.ChoixSorties = slices.Clone(f.ChoixInterfaces)
	for _, nom := range f.ChoixInterfaces {
		l := ligneInterface{Nom: nom, Mode: "absente"}
		if i := slices.IndexFunc(p.Interfaces, func(i agentproto.InterfaceProfil) bool { return i.Nom == nom }); i >= 0 {
			pi := p.Interfaces[i]
			l = ligneInterface{Nom: nom, Mode: pi.Mode, Adresses: strings.Join(pi.Adresses, "\n"), MTU: entier(pi.MTU)}
			if pi.Vitesse > 0 {
				l.Vitesse = strconv.Itoa(pi.Vitesse) + "-" + pi.Duplex
			}
		}
		f.Interfaces = append(f.Interfaces, l)
	}
	for i, v := range p.VLANs {
		f.VLANs = append(f.VLANs, ligneVLAN{Index: i, ID: strconv.Itoa(v.ID), Parent: v.Parent, Mode: v.Mode,
			Adresses: strings.Join(v.Adresses, "\n"), MTU: entier(v.MTU)})
		f.ChoixSorties = append(f.ChoixSorties, v.Parent+"."+strconv.Itoa(v.ID))
	}
	for i := range lignesEnPlus {
		f.VLANs = append(f.VLANs, ligneVLAN{Index: len(p.VLANs) + i, Mode: "dhcp"})
	}
	for i, rt := range p.Routes {
		f.Routes = append(f.Routes, ligneRoute{Index: i, Reseau: rt.Reseau, Via: rt.Via, Interface: rt.Interface})
	}
	for i := range lignesEnPlus {
		f.Routes = append(f.Routes, ligneRoute{Index: len(p.Routes) + i})
	}
	if g := p.Passerelle; g != nil {
		f.Passerelle = ligneRoute{Via: g.Adresse, Interface: g.Interface}
	}
	return f
}

func (a *appli) enregistrerProfil(w http.ResponseWriter, r *http.Request, id local.Identite) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	p, err := lireProfil(r.PostForm)
	if err == nil {
		err = a.s.EnregistrerProfil(id, p)
	}
	if err != nil {
		f := a.formulaire(p, r.PostFormValue("existant") != "")
		f.Interfaces, f.VLANs, f.Routes = relireLignes(r.PostForm, f)
		a.afficherEditeur(w, r, http.StatusUnprocessableEntity, f, i18n.T(langueDe(r), "box.network.error.profile", err.Error()))
		return
	}
	http.Redirect(w, r, "/reseau", http.StatusSeeOther)
}

// lireProfil lit le profil de l'éditeur. La validation du fond (CIDR,
// passerelle, VLAN, MTU) est celle du service ; ici, seulement la forme.
func lireProfil(v url.Values) (agentproto.Profil, error) {
	p := agentproto.Profil{Nom: strings.TrimSpace(v.Get("nom")), DNS: lignes(v.Get("dns"))}
	for _, nom := range clesIndexees(v, "if.", ".mode") {
		mode := v.Get("if." + nom + ".mode")
		if mode == "absente" || mode == "" {
			continue
		}
		mtu, err := entierLu(v.Get("if." + nom + ".mtu"))
		if err != nil {
			return p, fmt.Errorf("%s : MTU %w", nom, err)
		}
		i := agentproto.InterfaceProfil{Nom: nom, Mode: mode, Adresses: lignes(v.Get("if." + nom + ".adresses")), MTU: mtu}
		if vd := v.Get("if." + nom + ".vitesse"); vd != "" {
			vitesse, duplex, _ := strings.Cut(vd, "-")
			if i.Vitesse, err = strconv.Atoi(vitesse); err != nil {
				return p, fmt.Errorf("%s : vitesse %q", nom, vd)
			}
			i.Duplex = duplex
		}
		p.Interfaces = append(p.Interfaces, i)
	}
	for _, n := range clesIndexees(v, "vlan.", ".id") {
		pre := "vlan." + n + "."
		if strings.TrimSpace(v.Get(pre+"id")) == "" {
			continue
		}
		idv, err := strconv.Atoi(strings.TrimSpace(v.Get(pre + "id")))
		if err != nil {
			return p, fmt.Errorf("VLAN %q", v.Get(pre+"id"))
		}
		mtu, err := entierLu(v.Get(pre + "mtu"))
		if err != nil {
			return p, fmt.Errorf("VLAN %d : MTU %w", idv, err)
		}
		p.VLANs = append(p.VLANs, agentproto.VLANProfil{ID: idv, Parent: v.Get(pre + "parent"), Mode: v.Get(pre + "mode"),
			Adresses: lignes(v.Get(pre + "adresses")), MTU: mtu})
	}
	for _, n := range clesIndexees(v, "route.", ".reseau") {
		pre := "route." + n + "."
		if strings.TrimSpace(v.Get(pre+"reseau")) == "" {
			continue
		}
		p.Routes = append(p.Routes, agentproto.Route{Reseau: strings.TrimSpace(v.Get(pre + "reseau")),
			Via: strings.TrimSpace(v.Get(pre + "via")), Interface: v.Get(pre + "interface")})
	}
	if g := strings.TrimSpace(v.Get("passerelle.adresse")); g != "" {
		p.Passerelle = &agentproto.Passerelle{Adresse: g, Interface: v.Get("passerelle.interface")}
	}
	return p, nil
}

// relireLignes rend les lignes saisies, pour réafficher l'éditeur tel
// qu'il a été envoyé.
func relireLignes(v url.Values, f formProfil) ([]ligneInterface, []ligneVLAN, []ligneRoute) {
	var is []ligneInterface
	for _, l := range f.Interfaces {
		pre := "if." + l.Nom + "."
		if v.Has(pre + "mode") {
			l = ligneInterface{Nom: l.Nom, Mode: v.Get(pre + "mode"), Adresses: v.Get(pre + "adresses"), MTU: v.Get(pre + "mtu"), Vitesse: v.Get(pre + "vitesse")}
		}
		is = append(is, l)
	}
	var vs []ligneVLAN
	for i, n := range clesIndexees(v, "vlan.", ".id") {
		pre := "vlan." + n + "."
		vs = append(vs, ligneVLAN{Index: i, ID: v.Get(pre + "id"), Parent: v.Get(pre + "parent"), Mode: v.Get(pre + "mode"), Adresses: v.Get(pre + "adresses"), MTU: v.Get(pre + "mtu")})
	}
	var rs []ligneRoute
	for i, n := range clesIndexees(v, "route.", ".reseau") {
		pre := "route." + n + "."
		rs = append(rs, ligneRoute{Index: i, Reseau: v.Get(pre + "reseau"), Via: v.Get(pre + "via"), Interface: v.Get(pre + "interface")})
	}
	return is, vs, rs
}

// clesIndexees rend, triés, les X des champs préfixe+X+suffixe.
func clesIndexees(v url.Values, prefixe, suffixe string) []string {
	var l []string
	for cle := range v {
		if x, ok := strings.CutPrefix(cle, prefixe); ok {
			if x, ok = strings.CutSuffix(x, suffixe); ok && x != "" {
				l = append(l, x)
			}
		}
	}
	sort.Slice(l, func(i, j int) bool {
		a, ea := strconv.Atoi(l[i])
		b, eb := strconv.Atoi(l[j])
		if ea == nil && eb == nil {
			return a < b
		}
		return l[i] < l[j]
	})
	return l
}

// lignes découpe une saisie à une valeur par ligne (ou séparées par des
// espaces ou des virgules).
func lignes(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ' ' || r == ',' || r == '\t' })
}

func entier(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func entierLu(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q", s)
	}
	return n, nil
}
