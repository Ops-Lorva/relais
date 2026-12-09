package profils

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

func requete(mux *http.ServeMux, u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	var corps *strings.Reader
	if form != nil {
		corps = strings.NewReader(form.Encode())
	} else {
		corps = strings.NewReader("")
	}
	r := httptest.NewRequest(methode, chemin, corps)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
	return w
}

// bancPages : Nord et Sud, Nina technicienne du Nord, Ada admin, un
// boîtier au Nord avec un modèle de site.
func bancPages(t *testing.T) (*app.Deps, *http.ServeMux, int64, int64, int64, *app.Utilisateur, *app.Utilisateur) {
	t.Helper()
	d := apptest.Deps(t)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	nina := creerUtilisateur(t, d, "nina@example.test", "Nina", "technicien", false, nord)
	boitier := creerBoitier(t, d, "Relais-01", &nord)
	if _, err := Enregistrer(context.Background(), d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Atelier", "192.0.2.10"), "hub"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Register(mux, d)
	return d, mux, nord, sud, boitier, ada, nina
}

func TestEditeurEnregistre(t *testing.T) {
	d, mux, _, _, boitier, _, nina := bancPages(t)
	chemin := "/devices/" + strconv.FormatInt(boitier, 10) + "/profiles"
	w := requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network/profiles/new", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="if_0_nom" value="eth0"`) || !strings.Contains(w.Body.String(), `<option value="192.0.2.53">`) {
		t.Fatalf("éditeur : %d\n%s", w.Code, w.Body.String())
	}
	form := url.Values{
		"nom": {"Bureau"}, "ancien": {"0"},
		"if_0_nom": {"eth0"}, "if_0_mode": {"fixe"}, "if_0_adr": {"192.0.2.3/24", "", "198.51.100.3/24"}, "if_0_mtu": {""}, "if_0_vitesse": {"0"}, "if_0_duplex": {""},
		"vlan_0_id": {"20"}, "vlan_0_parent": {"eth0"}, "vlan_0_mode": {"dhcp"}, "vlan_0_adr": {""}, "vlan_0_mtu": {""},
		"vlan_1_id": {""}, "vlan_1_parent": {"eth0"}, "vlan_1_mode": {"fixe"},
		"route_0_reseau": {"203.0.113.0/24"}, "route_0_via": {"192.0.2.254"}, "route_0_if": {""},
		"gw": {"192.0.2.1"}, "gw_if": {"eth0"}, "dns": {"192.0.2.53", ""},
	}
	w = requete(mux, nina, "POST", chemin, form)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d\n%s", w.Code, w.Body.String())
	}
	propres, _ := ProfilsDuBoitier(context.Background(), d, boitier)
	if len(propres) != 1 {
		t.Fatalf("profils : %+v", propres)
	}
	p := propres[0].Profil
	if p.Nom != "Bureau" || len(p.Interfaces) != 1 || strings.Join(p.Interfaces[0].Adresses, ",") != "192.0.2.3/24,198.51.100.3/24" ||
		len(p.VLANs) != 1 || p.VLANs[0].ID != 20 || len(p.Routes) != 1 || p.Passerelle == nil || p.Passerelle.Adresse != "192.0.2.1" ||
		strings.Join(p.DNS, ",") != "192.0.2.53" {
		t.Errorf("profil enregistré : %+v", p)
	}

	// Une passerelle hors réseau : refus en français, saisie gardée.
	form.Set("nom", "Faux")
	form.Set("gw", "198.18.0.1")
	w = requete(mux, nina, "POST", chemin, form)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Passerelle 198.18.0.1 hors des réseaux de eth0") ||
		!strings.Contains(w.Body.String(), `value="198.51.100.3/24"`) {
		t.Fatalf("refus : %d\n%s", w.Code, w.Body.String())
	}
}

func TestEditerModeleDepuisLeBoitier(t *testing.T) {
	d, mux, nord, _, boitier, _, nina := bancPages(t)
	modeles, _ := ModelesDuSite(context.Background(), d, nord)
	w := requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network/profiles/"+strconv.FormatInt(modeles[0].ID, 10), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="ancien" value="0"`) {
		t.Fatalf("éditeur du modèle : %d", w.Code)
	}
	// Une technicienne ne modifie pas les modèles du site.
	if w := requete(mux, nina, "GET", "/sites/"+strconv.FormatInt(nord, 10)+"/profiles/new", nil); w.Code == http.StatusOK {
		t.Errorf("modèle ouvert à une technicienne")
	}
}

func TestTechnicienAutreSite(t *testing.T) {
	d, mux, _, sud, _, ada, nina := bancPages(t)
	autre := creerBoitier(t, d, "Relais-02", &sud)
	propre, _ := Enregistrer(context.Background(), d, acteur(ada), Cible{BoitierID: &autre}, 0, profilFixe("Sud", "198.51.100.10"), "hub")
	d.Agents.(*apptest.FauxAgents).Connecter(autre)
	base := "/devices/" + strconv.FormatInt(autre, 10) + "/profiles"
	for _, c := range []struct {
		methode, chemin string
		form            url.Values
	}{
		{"GET", base, nil},
		{"GET", base + "/new", nil},
		{"GET", base + "/" + strconv.FormatInt(propre.ID, 10) + "/edit", nil},
		{"POST", base, url.Values{"nom": {"x"}, "if_0_nom": {"eth0"}, "if_0_mode": {"dhcp"}}},
		{"POST", base + "/activate", url.Values{"nom": {"Sud"}}},
		{"POST", base + "/planned", url.Values{"nom": {"Sud"}}},
		{"POST", base + "/" + strconv.FormatInt(propre.ID, 10) + "/retire", url.Values{}},
	} {
		w := requete(mux, nina, c.methode, c.chemin, c.form)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Relais-02") {
			t.Errorf("%s %s : %d", c.methode, c.chemin, w.Code)
		}
	}
	if n := len(envois(t, d, autre, agentproto.TProfilActiver)); n != 0 {
		t.Errorf("%d activations envoyées", n)
	}
	if propres, _ := ProfilsDuBoitier(context.Background(), d, autre); len(propres) != 1 {
		t.Errorf("profils du Sud touchés : %+v", propres)
	}
}

func TestActiverDepuisLaPage(t *testing.T) {
	d, mux, _, _, boitier, _, nina := bancPages(t)
	chemin := "/devices/" + strconv.FormatInt(boitier, 10) + "/profiles"
	if w := requete(mux, nina, "POST", chemin+"/activate", url.Values{"nom": {"Atelier"}}); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), i18n.T("fr", "profiles.error.offline")) {
		t.Errorf("hors ligne : %d", w.Code)
	}
	d.Agents.(*apptest.FauxAgents).Connecter(boitier)
	if !strings.Contains(requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network", nil).Body.String(), `action="`+chemin+`/activate"`) {
		t.Error("bouton Activer absent en ligne")
	}
	if w := requete(mux, nina, "POST", chemin+"/activate", url.Values{"nom": {"Atelier"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("activation : %d", w.Code)
	}
	if n := len(envois(t, d, boitier, agentproto.TProfilActiver)); n != 1 {
		t.Errorf("%d activations envoyées", n)
	}
}

func TestEtatRetourAffiche(t *testing.T) {
	d, mux, _, _, boitier, _, nina := bancPages(t)
	if err := majEtat(context.Background(), d, boitier, agentproto.ProfilEtat{
		Nom: "Atelier", Etat: "retour", Raison: "passerelle injoignable", Depuis: 1796227290, Precedent: "DHCP",
	}); err != nil {
		t.Fatal(err)
	}
	corps := requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network", nil).Body.String()
	for _, attendu := range []string{"revenu au précédent", "passerelle injoignable", "<b>DHCP</b>"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("%q absent", attendu)
		}
	}
	e, _ := LireEtat(context.Background(), d, boitier)
	if e.Raison != "passerelle injoignable" || e.Actif != "DHCP" {
		t.Errorf("état %+v", e)
	}
}

// TestEditeurInterfacesDuBoitier : l'éditeur propose les interfaces
// ethernet remontées par le boîtier (etat.reseau.interfaces), celles des
// boîtiers du site pour un modèle ; eth0 sans remontée.
func TestEditeurInterfacesDuBoitier(t *testing.T) {
	d, mux, nord, _, boitier, ada, nina := bancPages(t)
	chemin := "/devices/" + strconv.FormatInt(boitier, 10) + "/network/profiles/new"
	reseau := `{"interfaces":[{"nom":"enp1s0","type":"ethernet","etat":"up"},{"nom":"enp2s0","type":"ethernet","etat":"down"},` +
		`{"nom":"wlan0","type":"wifi","etat":"up"},{"nom":"relais0","type":"wireguard","etat":"up"},{"nom":"enp1s0.20","type":"vlan","etat":"up"}]}`
	if _, err := d.DB.Exec(`UPDATE boitiers SET reseau_json = ? WHERE id = ?`, reseau, boitier); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		u      *app.Utilisateur
		chemin string
	}{{nina, chemin}, {ada, "/sites/" + strconv.FormatInt(nord, 10) + "/profiles/new"}} {
		b := requete(mux, c.u, "GET", c.chemin, nil).Body.String()
		for _, veut := range []string{`value="enp1s0"`, `value="enp2s0"`} {
			if !strings.Contains(b, veut) {
				t.Errorf("%s : %s absent", c.chemin, veut)
			}
		}
		for _, exclu := range []string{`value="wlan0"`, `value="relais0"`, `value="enp1s0.20"`} {
			if strings.Contains(b, exclu) {
				t.Errorf("%s : %s proposé", c.chemin, exclu)
			}
		}
	}
	// Le modèle du site garde ses interfaces (eth0), même absentes du boîtier.
	if b := requete(mux, ada, "GET", "/sites/"+strconv.FormatInt(nord, 10)+"/profiles/new", nil).Body.String(); !strings.Contains(b, `value="eth0"`) {
		t.Error("interface d'un modèle existant non proposée")
	}
}

// TestEditeurMiseEnPage : l'éditeur range ses sections en grille sur toute
// la largeur, dans l'ordre Nom, Passerelle, Interface, VLAN, Routes, DNS ;
// les éléments répétés portent des libellés distincts ; les champs qui
// dépendent de l'adressage sont marqués pour profil.js ; les noms des
// champs reçus par le serveur ne changent pas.
func TestEditeurMiseEnPage(t *testing.T) {
	_, mux, _, _, boitier, _, nina := bancPages(t)
	w := requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network/profiles/new", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	corps := w.Body.String()
	if strings.Contains(corps, `class="grid2"`) || !strings.Contains(corps, `<div class="profil-g">`) {
		t.Error("l'éditeur n'occupe pas la largeur de la page")
	}
	pos := -1
	for _, s := range []string{"<h2>Nom</h2>", "<h2>Passerelle</h2>", "<h2>Interface eth0</h2>", "<h2>VLAN</h2>", "<h2>Routes</h2>", "<h2>DNS</h2>"} {
		i := strings.Index(corps, s)
		if i <= pos {
			t.Errorf("section %q absente ou hors d'ordre", s)
		}
		pos = i
	}
	for _, m := range []string{
		">Adresse 1<", ">Adresse 2<", ">DNS 1<", ">DNS 2<", `aria-label="VLAN 2"`, `aria-label="Route 1"`,
		`<section class="pan" data-adressage>`, `name="if_0_mode" data-mode`, `name="vlan_0_mode" data-mode`,
		`data-si="adresse"`, `data-si="reglage"`, `/static/`, `profil.js"></script>`,
	} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	for nom, n := range map[string]int{`name="if_0_adr"`: 2, `name="vlan_0_adr"`: 2, `name="vlan_1_adr"`: 2, `name="vlan_1_id"`: 1, `name="route_0_reseau"`: 1, `name="dns"`: 2, `name="gw"`: 1} {
		if got := strings.Count(corps, nom); got != n {
			t.Errorf("%s : %d champs, %d attendus", nom, got, n)
		}
	}
	// Annuler puis Enregistrer, en tête et en pied, comme les autres formulaires.
	if strings.Count(corps, `>Annuler</a><button class="btn pri" type="submit">Enregistrer</button>`) != 2 {
		t.Error("boutons Annuler / Enregistrer")
	}
}

// TestEditeurProfilSansDNS : un profil enregistré sans DNS ("dns": null)
// n'empêche pas d'ouvrir l'éditeur.
func TestEditeurProfilSansDNS(t *testing.T) {
	d, mux, _, _, boitier, _, nina := bancPages(t)
	if _, err := d.DB.Exec(`UPDATE profils_reseau SET contenu = json_set(contenu, '$.dns', json('null'))`); err != nil {
		t.Fatal(err)
	}
	w := requete(mux, nina, "GET", "/devices/"+strconv.FormatInt(boitier, 10)+"/network/profiles/new", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("éditeur : %d", w.Code)
	}
}
