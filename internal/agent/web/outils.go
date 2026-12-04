package web

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Choix proposés par les formulaires des outils.
var (
	dureesCapture = []int{30, 60, 300, 900} // secondes, outils.DureeMaxCapture au plus
	profilsScan   = []string{"decouverte", "ports-courants", "ssh-telnet"}
)

const (
	tailleCapture  = 100 << 20 // octets, au plus par capture
	pingsParEssai  = 4
	filtresRetenus = 8
)

// nomHote : nom DNS saisi, jamais lu comme une option d'outil.
var nomHote = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,62}\.)*[a-zA-Z0-9-]{1,63}\.?$`)

// pageOutils tient les filtres de capture récents, proposés ensuite.
type pageOutils struct {
	a *appli

	mu      sync.Mutex
	filtres []string
}

func monterOutils(mux *http.ServeMux, a *appli) {
	o := &pageOutils{a: a}
	mux.HandleFunc("GET /outils", technicien(o.page))
	mux.HandleFunc("POST /outils/capture", technicien(o.capturer))
	mux.HandleFunc("POST /outils/scan", technicien(o.scanner))
	mux.HandleFunc("POST /outils/ping", technicien(o.ping))
	mux.HandleFunc("POST /outils/traceroute", technicien(o.traceroute))
	mux.HandleFunc("POST /outils/dns", technicien(o.resoudre))
	mux.HandleFunc("GET /outils/suivi/{id}", technicien(o.suivi))
	mux.HandleFunc("GET /outils/flux/{id}", technicien(o.flux))
	mux.HandleFunc("POST /outils/arreter/{id}", technicien(o.arreter))
}

// donneesOutils : page Outils.
type donneesOutils struct {
	Interfaces []string
	Durees     []int
	Filtres    []string
	Profils    []string
	Reseaux    []string // réseaux du boîtier, cibles de scan
	Cibles     []cible  // passerelle, voisins, hôtes du dernier scan
	Resultats  []resultatListe
	DNS        *outils.Resultat // résolution tout juste faite
	Suivi      string           // ID suivi en direct
	Simples    []string         // outils à une cible : ping, traceroute
}

// resultatListe est un résultat récent, heure lisible.
type resultatListe struct {
	outils.Resultat
	Debut string
}

type cible struct{ Adresse, Libelle string }

func (o *pageOutils) donnees() donneesOutils {
	e := o.a.s.Etat()
	o.mu.Lock()
	d := donneesOutils{Interfaces: o.a.s.Interfaces(), Durees: dureesCapture, Filtres: slices.Clone(o.filtres),
		Profils: profilsScan, Simples: []string{"ping", "traceroute"}}
	o.mu.Unlock()
	resultats := o.a.s.Outils().Liste()
	for _, r := range resultats {
		d.Resultats = append(d.Resultats, resultatListe{r, time.Unix(r.Debut, 0).Format("2006-01-02 15:04:05")})
	}
	for _, a := range e.Reseau.Adresses {
		if p, err := netip.ParsePrefix(a); err == nil && p.Addr().Is4() && !slices.Contains(d.Reseaux, p.Masked().String()) {
			d.Reseaux = append(d.Reseaux, p.Masked().String())
		}
	}
	ajouter := func(adresse, libelle string) {
		if adresse != "" && !slices.ContainsFunc(d.Cibles, func(c cible) bool { return c.Adresse == adresse }) {
			d.Cibles = append(d.Cibles, cible{adresse, libelle})
		}
	}
	ajouter(e.Reseau.Passerelle, "passerelle")
	for _, v := range e.Reseau.Voisins {
		ajouter(v.Adresse, v.Nom)
	}
	if e.Reseau.Voisin != nil {
		ajouter(e.Reseau.Voisin.Adresse, e.Reseau.Voisin.Nom)
	}
	// Hôtes du dernier scan.
	var dernier *outils.Resultat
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
	return d
}

func (o *pageOutils) page(w http.ResponseWriter, r *http.Request, id local.Identite) {
	o.afficher(w, r, http.StatusOK, "", o.donnees())
}

func (o *pageOutils) afficher(w http.ResponseWriter, r *http.Request, code int, message string, d donneesOutils) {
	o.a.afficher(w, r, "outils", Page{Titre: "box.tools.title", Nav: "outils", Donnees: d, Message: message, Erreur: message != "", Code: code})
}

func (o *pageOutils) refuser(w http.ResponseWriter, r *http.Request, cle string, args ...any) {
	o.afficher(w, r, http.StatusUnprocessableEntity, i18n.T(langueDe(r), cle, args...), o.donnees())
}

// lancer journalise l'outil lancé et passe à son suivi en direct.
func (o *pageOutils) lancer(w http.ResponseWriter, r *http.Request, id local.Identite, outil, detail, idOutil string, err error) {
	if err != nil {
		o.refuser(w, r, "box.tools.error.start", err.Error())
		return
	}
	o.a.s.Journal(id, "outils."+outil, detail)
	http.Redirect(w, r, "/outils/suivi/"+idOutil, http.StatusSeeOther)
}

// fond : un outil survit à la requête qui l'a lancé.
func fond(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }

func (o *pageOutils) capturer(w http.ResponseWriter, r *http.Request, id local.Identite) {
	iface, filtre := r.PostFormValue("interface"), r.PostFormValue("filtre")
	if !slices.Contains(o.a.s.Interfaces(), iface) {
		o.refuser(w, r, "box.tools.error.interface")
		return
	}
	duree, err := strconv.Atoi(r.PostFormValue("duree"))
	if err != nil || !slices.Contains(dureesCapture, duree) {
		o.refuser(w, r, "box.tools.error.duration")
		return
	}
	// Le filtre est vérifié par l'outil (dumpcap -d) avant tout lancement.
	idOutil, err := o.a.s.Outils().Capturer(fond(r), outils.Capture{Interface: iface, Filtre: filtre,
		Duree: time.Duration(duree) * time.Second, TailleMax: tailleCapture})
	if err == nil && filtre != "" {
		o.retenir(filtre)
	}
	detail := fmt.Sprintf("%s %ds", iface, duree)
	if filtre != "" {
		detail += " " + filtre
	}
	o.lancer(w, r, id, "capture", detail, idOutil, err)
}

func (o *pageOutils) retenir(filtre string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.filtres = slices.DeleteFunc(o.filtres, func(f string) bool { return f == filtre })
	o.filtres = append([]string{filtre}, o.filtres...)
	if len(o.filtres) > filtresRetenus {
		o.filtres = o.filtres[:filtresRetenus]
	}
}

func (o *pageOutils) scanner(w http.ResponseWriter, r *http.Request, id local.Identite) {
	profil := r.PostFormValue("profil")
	if !slices.Contains(profilsScan, profil) {
		o.refuser(w, r, "box.tools.error.profile")
		return
	}
	c := choix(r)
	if p, err := netip.ParsePrefix(c); err == nil && p.Addr().Is4() {
		c = p.Masked().String()
	} else if a, err := netip.ParseAddr(c); err != nil || !a.Is4() {
		o.refuser(w, r, "box.tools.error.target")
		return
	}
	idOutil, err := o.a.s.Outils().Scanner(fond(r), outils.Scan{Profil: profil, Cible: c})
	o.lancer(w, r, id, "scan", profil+" "+c, idOutil, err)
}

func (o *pageOutils) ping(w http.ResponseWriter, r *http.Request, id local.Identite) {
	c, ok := cibleHote(r)
	if !ok {
		o.refuser(w, r, "box.tools.error.target")
		return
	}
	idOutil, err := o.a.s.Outils().Ping(fond(r), c, pingsParEssai)
	o.lancer(w, r, id, "ping", c, idOutil, err)
}

func (o *pageOutils) traceroute(w http.ResponseWriter, r *http.Request, id local.Identite) {
	c, ok := cibleHote(r)
	if !ok {
		o.refuser(w, r, "box.tools.error.target")
		return
	}
	idOutil, err := o.a.s.Outils().Traceroute(fond(r), c)
	o.lancer(w, r, id, "traceroute", c, idOutil, err)
}

func (o *pageOutils) resoudre(w http.ResponseWriter, r *http.Request, id local.Identite) {
	nom := r.PostFormValue("nom")
	serveur := choix(r)
	if !nomHote.MatchString(nom) {
		o.refuser(w, r, "box.tools.error.name")
		return
	}
	if a, err := netip.ParseAddr(serveur); serveur != "" && (err != nil || !a.Is4()) {
		o.refuser(w, r, "box.tools.error.target")
		return
	}
	res, err := o.a.s.Outils().Resoudre(r.Context(), nom, serveur)
	if err != nil {
		o.refuser(w, r, "box.tools.error.start", err.Error())
		return
	}
	detail := nom
	if serveur != "" {
		detail += " @" + serveur
	}
	o.a.s.Journal(id, "outils.dns", detail)
	d := o.donnees()
	d.DNS = &res
	o.afficher(w, r, http.StatusOK, "", d)
}

func (o *pageOutils) suivi(w http.ResponseWriter, r *http.Request, id local.Identite) {
	d := o.donnees()
	d.Suivi = r.PathValue("id")
	o.afficher(w, r, http.StatusOK, "", d)
}

// flux sert la sortie de l'outil au fil de l'eau, en texte, puis sa fin.
func (o *pageOutils) flux(w http.ResponseWriter, r *http.Request, id local.Identite) {
	lignes, resultat, err := o.a.s.Outils().Suivre(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	vider := func() {}
	if f, ok := w.(http.Flusher); ok {
		vider = f.Flush
	}
	vider()
	for {
		select {
		case <-r.Context().Done():
			return
		case l, ouvert := <-lignes:
			if !ouvert {
				res := resultat()
				if res.Erreur != "" {
					fmt.Fprintln(w, i18n.T(langueDe(r), "box.tools.flux.error", res.Erreur))
				}
				if res.Fichier != "" {
					fmt.Fprintln(w, i18n.T(langueDe(r), "box.tools.flux.file", res.Fichier))
				}
				fmt.Fprintln(w, i18n.T(langueDe(r), "box.tools.flux.end"))
				return
			}
			fmt.Fprintln(w, l)
			vider()
		}
	}
}

func (o *pageOutils) arreter(w http.ResponseWriter, r *http.Request, id local.Identite) {
	idOutil := r.PathValue("id")
	if err := o.a.s.Outils().Arreter(idOutil); err != nil {
		o.refuser(w, r, "box.tools.error.stop", err.Error())
		return
	}
	o.a.s.Journal(id, "outils.arreter", idOutil)
	http.Redirect(w, r, "/outils", http.StatusSeeOther)
}

// choix rend la cible saisie si elle l'est, sinon celle choisie.
func choix(r *http.Request) string {
	if s := r.PostFormValue("saisie"); s != "" {
		return s
	}
	return r.PostFormValue("cible")
}

// cibleHote : adresse IPv4 ou nom d'hôte.
func cibleHote(r *http.Request) (string, bool) {
	c := choix(r)
	if a, err := netip.ParseAddr(c); err == nil {
		return a.String(), a.Is4()
	}
	return c, nomHote.MatchString(c)
}
