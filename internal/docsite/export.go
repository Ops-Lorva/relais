package docsite

import (
	"bytes"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/classeur"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// lienTexte returns what is plugged into a side, as text.
func lienTexte(l Lien, t func(string, ...any) string) (quoi, port string) {
	switch {
	case l.ID != 0:
		quoi = l.Nom
		if l.Face == FaceArriere {
			quoi += " · " + t("sitedoc.face.arriere")
		}
		port = l.PortTexte()
	default:
		quoi = l.Texte
	}
	return quoi, port
}

// nomFichier reduces a name to what a file name can carry safely.
func nomFichier(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	if n := strings.Trim(b.String(), "-"); n != "" {
		return n
	}
	return "site"
}

// Colours of the workbook's tabs, per family of sheets.
const (
	ongletVue          = "1F2933"
	ongletReseaux      = "3B6FD9"
	ongletEquipements  = "2E9E5B"
	ongletBaies        = "E0A100"
	ongletBrassage     = "8B5CF6"
	ongletIdentifiants = "D64545"
)

// feuillesExport: what an export can contain, as chosen.
var feuillesExport = []string{"reseaux", "equipements", "baies", "brassage"}

// exporter serves the site's documentation as a workbook. GET:
// everything, without the credentials. POST: the ticked sheets ("feuille"
// field) and, if "identifiants" is ticked, the credentials with their
// values, for whoever has the right to display them and under elevation.
func exporter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	choix := map[string]bool{}
	for _, f := range feuillesExport {
		choix[f] = true
	}
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		choix = map[string]bool{}
		for _, f := range r.PostForm["feuille"] {
			choix[f] = true
		}
		if r.PostForm.Get("identifiants") == "1" {
			if !app.UtilisateurDe(r.Context()).Peut(droits.IdentifiantsVoir) {
				ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
				return
			}
			auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { ecrireClasseur(w, r, d, s, choix, true) })(w, r)
			return
		}
	}
	ecrireClasseur(w, r, d, s, choix, false)
}

// occupation returns the share, from 0 to 100, of the addresses of an
// IPv4 subnet already taken; false for a subnet too large or unreadable.
func occupation(p netip.Prefix, prises int) (int, bool) {
	if !p.IsValid() || !p.Addr().Is4() || p.Bits() < 16 {
		return 0, false
	}
	hotes := 1 << (32 - p.Bits())
	if hotes > 2 {
		hotes -= 2
	}
	return min(100, (prises*100+hotes-1)/hotes), true
}

// ecrireClasseur writes the workbook: an overview that leads to the
// other sheets, then the chosen sheets.
func ecrireClasseur(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, choix map[string]bool, avecIdentifiants bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	t := func(cle string, args ...any) string { return i18n.TC(ctx, cle, args...) }
	reseaux, err := Reseaux(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	equipements, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	baies, err := Baies(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reservations, err := reservationsDuSite(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	wifis, err := Wifis(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var coffre []identifiants.Exporte
	if avecIdentifiants {
		if coffre, err = identifiants.Exporter(ctx, d, u, s.ID, s.Nom); err != nil {
			erreurInterne(w, r, err)
			return
		}
		defer func() {
			for _, x := range coffre {
				clear(x.Valeurs)
			}
		}()
		// The Wi-Fi passwords go with the credentials' values, read after
		// their export is logged, as a credential's password.
		for _, x := range wifis {
			if !x.AvecMotDePasse || x.Securite == "ouvert" {
				continue
			}
			mdp, err := motDePasseWifi(ctx, d, s.ID, x.ID)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			coffre = append(coffre, identifiants.Exporte{Nom: x.SSID, Cible: t("sitedoc.wifi"), Valeurs: map[string]string{colonneMotDePasse: mdp}})
		}
	}
	nomReseau := map[int64]string{}
	prefixes := make([]netip.Prefix, len(reseaux))
	for k, x := range reseaux {
		nomReseau[x.ID] = x.Nom
		prefixes[k], _ = netip.ParsePrefix(x.SousReseau)
	}
	// A device goes into the sheet of its address's network; its other
	// addresses are in a column there.
	parReseau := make([][]Equipement, len(reseaux))
	var sansReseau []Equipement
	for _, e := range equipements {
		place := false
		if a, err := netip.ParseAddr(e.Adresse); err == nil {
			for k, p := range prefixes {
				if p.IsValid() && p.Contains(a) {
					parReseau[k], place = append(parReseau[k], e), true
					break
				}
			}
		}
		if !place {
			sansReseau = append(sansReseau, e)
		}
	}

	c := classeur.Nouveau()
	vue := c.Feuille(t("sitedoc.export.overview"), 36, 16, 22, 16, 18)
	vue.Onglet = ongletVue
	retour := func(f *classeur.Feuille) {
		f.Ligne(classeur.Cellule{Texte: "← " + vue.Nom, Style: classeur.Lien, Vers: vue.Nom})
	}
	// vers returns a cell that leads to sheet f, or the text alone if the
	// sheet is not in the export.
	vers := func(f *classeur.Feuille, texte string) classeur.Cellule {
		if f == nil {
			return classeur.T(texte)
		}
		return classeur.Cellule{Texte: texte, Style: classeur.Lien, Vers: f.Nom}
	}
	var autres [][]classeur.Cellule // sheets other than networks and racks

	if choix["reseaux"] {
		f := c.Feuille(t("ui.site.tab.networks"), 26, 8, 20, 16, 16, 16, 40)
		f.Onglet = ongletReseaux
		retour(f)
		var lignes [][]classeur.Cellule
		for _, x := range reseaux {
			vlan := classeur.T("")
			if x.VLAN != 0 {
				vlan = classeur.N(x.VLAN)
			}
			lignes = append(lignes, []classeur.Cellule{classeur.T(x.Nom), vlan, classeur.T(x.SousReseau), classeur.T(x.Passerelle), classeur.T(x.DHCPDebut), classeur.T(x.DHCPFin), classeur.T(x.Note)})
		}
		f.Table([]string{t("sitedoc.field.name"), t("sitedoc.field.vlan"), t("sitedoc.field.subnet"), t("sitedoc.field.gateway"),
			t("sitedoc.field.dhcp_start"), t("sitedoc.field.dhcp_end"), t("sitedoc.field.note")}, lignes)
		if len(wifis) > 0 {
			lignes = nil
			for _, x := range wifis {
				lignes = append(lignes, []classeur.Cellule{classeur.T(x.SSID), classeur.T(x.Securite), classeur.T(x.Reseau), classeur.T(x.Note)})
			}
			f.Vide()
			f.Table([]string{t("sitedoc.field.ssid"), t("sitedoc.field.security"), t("sitedoc.field.network"), t("sitedoc.field.note")}, lignes)
		}
		lignes = nil
		for _, x := range reseaux {
			for _, v := range reservations[x.ID] {
				lignes = append(lignes, []classeur.Cellule{classeur.T(x.Nom), classeur.T(v.Adresse), classeur.T(v.Libelle)})
			}
		}
		if len(lignes) > 0 {
			f.Vide()
			f.Table([]string{t("sitedoc.export.reserved_addresses"), t("sitedoc.field.address"), t("sitedoc.field.label")}, lignes)
		}
		autres = append(autres, []classeur.Cellule{vers(f, f.Nom), classeur.N(len(reseaux))})
	}

	feuilleEquipements := func(nom string, l []Equipement) *classeur.Feuille {
		f := c.Feuille(nom, 28, 18, 16, 22, 20, 16, 19, 22, 14, 8, 8, 40)
		f.Onglet = ongletEquipements
		retour(f)
		var lignes [][]classeur.Cellule
		for _, e := range l {
			var autresAdresses []string
			for _, i := range e.Autres() {
				autresAdresses = append(autresAdresses, strings.TrimSpace(i.Nom+" "+i.Adresse))
			}
			u, ports := classeur.T(""), classeur.T("")
			if e.BaieID != 0 {
				u = classeur.N(e.PositionU)
			}
			if e.Ports > 0 {
				ports = classeur.N(e.Ports)
			}
			lignes = append(lignes, []classeur.Cellule{classeur.T(e.Nom), classeur.T(t("sitedoc.type." + e.Genre())), classeur.T(e.Marque), classeur.T(e.Modele), classeur.T(e.NumeroSerie),
				classeur.T(e.Adresse), classeur.T(e.MAC), classeur.T(strings.Join(autresAdresses, ", ")), classeur.T(e.Baie), u, ports, classeur.T(e.Note)})
		}
		f.Table([]string{t("sitedoc.field.name"), t("sitedoc.field.type"), t("sitedoc.field.brand"), t("sitedoc.field.model"), t("sitedoc.field.serial"),
			t("sitedoc.field.address"), t("sitedoc.field.mac"), t("sitedoc.export.other_addresses"), t("sitedoc.field.rack"), "U", t("sitedoc.field.ports"), t("sitedoc.field.note")}, lignes)
		return f
	}
	var lignesReseaux [][]classeur.Cellule
	for k, x := range reseaux {
		nom := t("ui.site.tab.equipment") + " " + x.Nom
		if x.VLAN != 0 {
			nom = "VLAN " + strconv.Itoa(x.VLAN) + " " + x.Nom
		}
		var f *classeur.Feuille
		if choix["equipements"] {
			f = feuilleEquipements(nom, parReseau[k])
		}
		vlan, part := classeur.T(""), classeur.T("")
		if x.VLAN != 0 {
			vlan = classeur.N(x.VLAN)
		}
		if p, ok := occupation(prefixes[k], len(parReseau[k])+len(reservations[x.ID])); ok {
			part = classeur.N(p)
		}
		lignesReseaux = append(lignesReseaux, []classeur.Cellule{vers(f, x.Nom), vlan, classeur.T(x.SousReseau), classeur.N(len(parReseau[k])), part})
	}
	if len(sansReseau) > 0 {
		var f *classeur.Feuille
		if choix["equipements"] {
			f = feuilleEquipements(t("sitedoc.export.no_network"), sansReseau)
		}
		lignesReseaux = append(lignesReseaux, []classeur.Cellule{vers(f, t("sitedoc.export.no_network")), classeur.T(""), classeur.T(""), classeur.N(len(sansReseau)), classeur.T("")})
	}

	// The NAT rules of the routers and firewalls go with the devices.
	if choix["equipements"] {
		rules, err := SiteNATRules(ctx, d, s.ID, equipements)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if len(rules) > 0 {
			nom := map[int64]string{}
			for _, e := range equipements {
				nom[e.ID] = e.Nom
			}
			f := c.Feuille(t("sitedoc.nat.sheet"), 20, 24, 20, 10, 20, 12, 18, 20, 12, 26, 18, 18, 10, 40)
			f.Onglet = ongletEquipements
			retour(f)
			var lignes [][]classeur.Cellule
			for _, x := range rules {
				translated, state := x.TranslatedAddress, t("sitedoc.nat.enabled")
				if x.Kind == NATOutbound && translated == "" {
					translated = t("sitedoc.nat.interface_address")
				}
				if !x.Enabled {
					state = t("sitedoc.nat.disabled")
				}
				lignes = append(lignes, []classeur.Cellule{classeur.T(nom[x.EquipmentID]), classeur.T(x.Name), classeur.T(t("sitedoc.nat.kind." + x.Kind)),
					classeur.T(t("sitedoc.nat.protocol." + x.Protocol)), classeur.T(x.Outside), classeur.T(x.ExternalPort), classeur.T(x.InternalAddress),
					classeur.T(x.TargetName), classeur.T(x.InternalPort), classeur.T(x.AllowedSource), classeur.T(x.SourceNetwork), classeur.T(translated),
					classeur.T(state), classeur.T(x.Note)})
			}
			f.Table([]string{t("sitedoc.field.equipment"), t("sitedoc.field.name"), t("sitedoc.field.type"), t("sitedoc.nat.protocol"), t("sitedoc.nat.outside"),
				t("sitedoc.nat.external_port"), t("sitedoc.nat.internal_address"), t("sitedoc.nat.target"), t("sitedoc.nat.internal_port"),
				t("sitedoc.nat.allowed_source"), t("sitedoc.nat.source_network"), t("sitedoc.nat.translated_address"), t("sitedoc.nat.state"), t("sitedoc.field.note")}, lignes)
			autres = append(autres, []classeur.Cellule{vers(f, f.Nom), classeur.N(len(rules))})
		}
	}

	// The web bookmarks of the site go with the devices too, for an
	// account with the Web tab's right.
	if choix["equipements"] && app.UtilisateurDe(ctx).Peut(droits.WebOuvrir) {
		l, err := WebBookmarks(ctx, d, s.ID)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if len(l) > 0 {
			f := c.Feuille(t("sitedoc.bookmark.sheet"), 30, 50)
			f.Onglet = ongletEquipements
			retour(f)
			var lignes [][]classeur.Cellule
			for _, x := range l {
				lignes = append(lignes, []classeur.Cellule{classeur.T(x.Name), classeur.T(x.URL)})
			}
			f.Table([]string{t("sitedoc.bookmark.name"), t("sitedoc.bookmark.url")}, lignes)
			autres = append(autres, []classeur.Cellule{vers(f, f.Nom), classeur.N(len(l))})
		}
	}

	// brassage writes the documented ports of the devices of l into the
	// sheet returned by feuille, requested if there is a line to write;
	// returns the number of lines written.
	brassage := func(feuille func() *classeur.Feuille, l []Equipement) (int, error) {
		var lignes [][]classeur.Cellule
		for _, e := range l {
			if e.Ports == 0 {
				continue
			}
			ports, err := PortsDe(ctx, d, e)
			if err != nil {
				return 0, err
			}
			for _, p := range ports {
				// The medium alone (every panel port has one) does not make a line.
				if p.Libelle == "" && p.Connecteur == "" && p.Mode == "" && p.ReseauID == 0 && len(p.Tagues) == 0 && p.Adresse == "" && p.Avant.Vide() && p.Arriere.Vide() {
					continue
				}
				connecteur := strings.ToUpper(p.Connecteur)
				if p.Support != "" {
					connecteur = t("sitedoc.support." + p.Support)
				}
				mode := ""
				if p.Mode != "" {
					mode = t("sitedoc.mode." + p.Mode)
				}
				reseau := nomReseau[p.ReseauID]
				for k, id := range p.Tagues {
					if k == 0 {
						reseau += " + "
					} else {
						reseau += ", "
					}
					reseau += nomReseau[id]
				}
				avant, portAvant := lienTexte(p.Avant, t)
				arriere, portArriere := lienTexte(p.Arriere, t)
				// A modular panel's port by its name, any other by its number.
				numero := classeur.N(p.Numero)
				if e.Modular() {
					numero = classeur.T(e.PortName(p.Numero))
				}
				lignes = append(lignes, []classeur.Cellule{classeur.T(e.Nom), numero, classeur.T(p.Libelle), classeur.T(connecteur), classeur.T(mode),
					classeur.T(reseau), classeur.T(avant), classeur.T(portAvant), classeur.T(arriere), classeur.T(portArriere)})
			}
		}
		if len(lignes) == 0 {
			return 0, nil
		}
		f := feuille()
		f.Vide()
		f.Table([]string{t("sitedoc.field.equipment"), t("sitedoc.export.port"), t("sitedoc.field.label"), t("sitedoc.field.connector"), t("sitedoc.field.mode"),
			t("sitedoc.field.network"), t("sitedoc.field.plugged"), t("sitedoc.export.port"), t("sitedoc.face.arriere"), t("sitedoc.export.port")}, lignes)
		return len(lignes), nil
	}
	var lignesBaies [][]classeur.Cellule
	occupes, total := 0, 0
	for _, b := range baies {
		occupes, total = occupes+b.Occupes, total+b.Hauteur
		var f *classeur.Feuille
		if choix["baies"] {
			f = c.Feuille(t("sitedoc.field.rack")+" "+b.Nom, 24, 28, 22, 16, 22, 22, 26, 8, 26, 8)
			f.Onglet = ongletBaies
			retour(f)
			f.Ligne(classeur.Cellule{Texte: b.Nom, Style: classeur.Titre})
			f.Hauteur(28)
			f.Textes(classeur.Discret, strings.TrimSpace(b.Emplacement+"  "+b.Note))
			f.Vide()
			var dedans []Equipement
			for _, e := range equipements {
				if e.BaieID == b.ID {
					dedans = append(dedans, e)
				}
			}
			reserves, err := Reserves(ctx, d, b.ID)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			var lignes [][]classeur.Cellule
		unites:
			for n := b.Hauteur; n >= 1; n-- {
				ligne := func(style int, textes ...string) []classeur.Cellule {
					l := []classeur.Cellule{{Texte: strconv.Itoa(n), Nombre: true, Style: style}}
					for k := 0; k < 6; k++ {
						x := classeur.Cellule{Style: style}
						if k < len(textes) {
							x.Texte = textes[k]
						}
						l = append(l, x)
					}
					return l
				}
				for _, e := range dedans {
					if n >= e.PositionU && n <= e.HautU() {
						lignes = append(lignes, ligne(classeur.Occupe, e.Nom, t("sitedoc.type."+e.Genre()), e.Marque, e.Modele, e.NumeroSerie, e.Adresse))
						continue unites
					}
				}
				for _, x := range reserves {
					if n >= x.PositionU && n <= x.PositionU+x.HauteurU-1 {
						lignes = append(lignes, ligne(classeur.Reserve, x.Libelle, t("sitedoc.export.reserved")))
						continue unites
					}
				}
				lignes = append(lignes, ligne(classeur.Libre))
			}
			f.Table([]string{"U", t("sitedoc.field.equipment"), t("sitedoc.field.type"), t("sitedoc.field.brand"), t("sitedoc.field.model"), t("sitedoc.field.serial"), t("sitedoc.field.address")}, lignes)
			if choix["brassage"] {
				if _, err := brassage(func() *classeur.Feuille { return f }, dedans); err != nil {
					erreurInterne(w, r, err)
					return
				}
			}
		}
		part := 0
		if b.Hauteur > 0 {
			part = b.Occupes * 100 / b.Hauteur
		}
		lignesBaies = append(lignesBaies, []classeur.Cellule{vers(f, b.Nom), classeur.T(b.Emplacement), classeur.N(b.Hauteur), classeur.N(b.Occupes), classeur.N(part)})
	}
	if choix["brassage"] {
		var horsBaie []Equipement
		for _, e := range equipements {
			if e.BaieID == 0 || !choix["baies"] {
				horsBaie = append(horsBaie, e)
			}
		}
		var f *classeur.Feuille
		n, err := brassage(func() *classeur.Feuille {
			nom := t("sitedoc.export.patching_elsewhere")
			if !choix["baies"] {
				nom = t("ui.site.export.patching")
			}
			f = c.Feuille(nom, 24, 8, 28, 10, 12, 22, 26, 8, 26, 8)
			f.Onglet = ongletBrassage
			retour(f)
			return f
		}, horsBaie)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if f != nil {
			autres = append(autres, []classeur.Cellule{vers(f, f.Nom), classeur.N(n)})
		}
	}
	if avecIdentifiants {
		f := c.Feuille(t("ui.site.tab.credentials"), 28, 24, 22, 26, 22, 40, 22)
		f.Onglet = ongletIdentifiants
		retour(f)
		entetes := []string{t("sitedoc.field.name"), t("sitedoc.export.target")}
		for _, col := range identifiants.Colonnes() {
			entetes = append(entetes, t("credentials.field."+col))
		}
		var lignes [][]classeur.Cellule
		for _, x := range coffre {
			l := []classeur.Cellule{classeur.T(x.Nom), classeur.T(x.Cible)}
			for _, col := range identifiants.Colonnes() {
				l = append(l, classeur.T(x.Valeurs[col]))
			}
			lignes = append(lignes, l)
		}
		f.Table(entetes, lignes)
		autres = append(autres, []classeur.Cellule{vers(f, f.Nom), classeur.N(len(coffre))})
	}

	// The overview: the site, its figures, then the way to each sheet.
	vue.Textes(classeur.Titre, s.Nom)
	vue.Hauteur(30)
	vue.Textes(classeur.Discret, time.Now().Format("2006-01-02 15:04")+" · "+u.Nom)
	vue.Vide()
	vue.Ligne(classeur.Cellule{Texte: strconv.Itoa(len(reseaux)), Nombre: true, Style: classeur.Chiffre}, classeur.Cellule{Texte: strconv.Itoa(len(equipements)), Nombre: true, Style: classeur.Chiffre},
		classeur.Cellule{Texte: strconv.Itoa(len(baies)), Nombre: true, Style: classeur.Chiffre}, classeur.Cellule{Texte: strconv.Itoa(occupes) + " / " + strconv.Itoa(total), Style: classeur.Chiffre})
	vue.Hauteur(38)
	vue.Textes(classeur.Etiquette, t("ui.site.tab.networks"), t("ui.site.tab.equipment"), t("ui.site.tab.racks"), t("sitedoc.export.used_units"))
	section := func(titre string) {
		vue.Vide()
		vue.Textes(classeur.Section, titre, "", "", "", "")
		vue.Hauteur(22)
	}
	if len(lignesReseaux) > 0 {
		section(t("ui.site.tab.networks"))
		de := vue.Table([]string{t("sitedoc.field.network"), t("sitedoc.field.vlan"), t("sitedoc.field.subnet"), t("ui.site.tab.equipment"), t("sitedoc.export.usage")}, lignesReseaux)
		vue.Barres(4, de, de+len(lignesReseaux)-1)
	}
	if len(lignesBaies) > 0 {
		section(t("ui.site.tab.racks"))
		de := vue.Table([]string{t("sitedoc.field.rack"), t("sitedoc.field.location"), t("sitedoc.field.height"), t("sitedoc.export.used_units"), t("sitedoc.export.usage")}, lignesBaies)
		vue.Barres(4, de, de+len(lignesBaies)-1)
	}
	if len(autres) > 0 {
		section(t("sitedoc.export.other_sheets"))
		vue.Table([]string{t("sitedoc.export.sheet"), t("sitedoc.export.content")}, autres)
	}

	var b bytes.Buffer
	if err := c.Ecrire(&b); err != nil {
		erreurInterne(w, r, err)
		return
	}
	noter(ctx, d, u, "journal.site_exported", s.Nom, s)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+nomFichier(s.Nom)+"-"+time.Now().Format("2006-01-02")+`.xlsx"`)
	w.Header().Set("Content-Length", strconv.Itoa(b.Len()))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b.Bytes())
}
