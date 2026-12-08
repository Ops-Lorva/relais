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
	"github.com/Ops-Lorva/relais/internal/classeur"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// lienTexte rend ce qui est branché sur une face, en texte.
func lienTexte(l Lien, t func(string, ...any) string) (quoi, port string) {
	switch {
	case l.ID != 0:
		quoi = l.Nom
		if l.Face == FaceArriere {
			quoi += " · " + t("sitedoc.face.arriere")
		}
		if l.Port != 0 {
			port = strconv.Itoa(l.Port)
		}
	default:
		quoi = l.Texte
	}
	return quoi, port
}

// nomFichier ramène un nom à ce qu'un nom de fichier porte sans souci.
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

// exporter sert la documentation du site en classeur : une vue
// d'ensemble qui mène aux autres feuilles, les réseaux, une feuille
// d'équipements par réseau, une feuille par baie. Les identifiants n'y
// sont pas.
func exporter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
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
	nomReseau := map[int64]string{}
	prefixes := make([]netip.Prefix, len(reseaux))
	for k, x := range reseaux {
		nomReseau[x.ID] = x.Nom
		prefixes[k], _ = netip.ParsePrefix(x.SousReseau)
	}
	// Un équipement va dans la feuille du réseau de son adresse ; ses
	// autres adresses y sont en colonne.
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
	vue := c.Feuille(t("sitedoc.export.overview"), 44, 18, 22, 16)
	vue.Textes(classeur.Titre, s.Nom)
	vue.Textes(classeur.Discret, time.Now().Format("2006-01-02 15:04"))
	vue.Vide()
	vue.Textes(classeur.Entete, t("sitedoc.export.sheet"), t("sitedoc.export.content"), "", "")
	sommaire := func(f *classeur.Feuille, contenu ...classeur.Cellule) {
		vue.Ligne(append([]classeur.Cellule{{Texte: f.Nom, Style: classeur.Lien, Vers: f.Nom}}, contenu...)...)
	}
	retour := func(f *classeur.Feuille) {
		f.Ligne(classeur.Cellule{Texte: "← " + vue.Nom, Style: classeur.Lien, Vers: vue.Nom})
	}

	fr := c.Feuille(t("ui.site.tab.networks"), 26, 8, 20, 16, 16, 16, 40)
	sommaire(fr, classeur.N(len(reseaux)))
	retour(fr)
	fr.Textes(classeur.Entete, t("sitedoc.field.name"), t("sitedoc.field.vlan"), t("sitedoc.field.subnet"), t("sitedoc.field.gateway"),
		t("sitedoc.field.dhcp_start"), t("sitedoc.field.dhcp_end"), t("sitedoc.field.note"))
	for _, x := range reseaux {
		vlan := classeur.T("")
		if x.VLAN != 0 {
			vlan = classeur.N(x.VLAN)
		}
		fr.Ligne(classeur.T(x.Nom), vlan, classeur.T(x.SousReseau), classeur.T(x.Passerelle), classeur.T(x.DHCPDebut), classeur.T(x.DHCPFin), classeur.T(x.Note))
	}
	if len(wifis) > 0 {
		fr.Vide()
		fr.Textes(classeur.Entete, t("sitedoc.field.ssid"), t("sitedoc.field.security"), t("sitedoc.field.network"), t("sitedoc.field.note"))
		for _, x := range wifis {
			fr.Textes(classeur.Normal, x.SSID, x.Securite, x.Reseau, x.Note)
		}
	}
	nb := 0
	for _, l := range reservations {
		nb += len(l)
	}
	if nb > 0 {
		fr.Vide()
		fr.Textes(classeur.Entete, t("sitedoc.export.reserved_addresses"), t("sitedoc.field.address"), t("sitedoc.field.label"))
		for _, x := range reseaux {
			for _, v := range reservations[x.ID] {
				fr.Textes(classeur.Normal, x.Nom, v.Adresse, v.Libelle)
			}
		}
	}

	feuilleEquipements := func(nom string, l []Equipement) {
		f := c.Feuille(nom, 28, 18, 16, 22, 20, 16, 19, 22, 14, 8, 8, 40)
		sommaire(f, classeur.N(len(l)))
		retour(f)
		f.Textes(classeur.Entete, t("sitedoc.field.name"), t("sitedoc.field.type"), t("sitedoc.field.brand"), t("sitedoc.field.model"), t("sitedoc.field.serial"),
			t("sitedoc.field.address"), t("sitedoc.field.mac"), t("sitedoc.export.other_addresses"), t("sitedoc.field.rack"), "U", t("sitedoc.field.ports"), t("sitedoc.field.note"))
		for _, e := range l {
			var autres []string
			for _, i := range e.Interfaces {
				if i.Adresse != "" && i.Adresse != e.Adresse {
					autres = append(autres, strings.TrimSpace(i.Nom+" "+i.Adresse))
				}
			}
			u, ports := classeur.T(""), classeur.T("")
			if e.BaieID != 0 {
				u = classeur.N(e.PositionU)
			}
			if e.Ports > 0 {
				ports = classeur.N(e.Ports)
			}
			f.Ligne(classeur.T(e.Nom), classeur.T(t("sitedoc.type."+e.Genre())), classeur.T(e.Marque), classeur.T(e.Modele), classeur.T(e.NumeroSerie),
				classeur.T(e.Adresse), classeur.T(e.MAC), classeur.T(strings.Join(autres, ", ")), classeur.T(e.Baie), u, ports, classeur.T(e.Note))
		}
	}
	for k, x := range reseaux {
		nom := t("ui.site.tab.equipment") + " " + x.Nom
		if x.VLAN != 0 {
			nom = "VLAN " + strconv.Itoa(x.VLAN) + " " + x.Nom
		}
		feuilleEquipements(nom, parReseau[k])
	}
	if len(sansReseau) > 0 {
		feuilleEquipements(t("sitedoc.export.no_network"), sansReseau)
	}

	// brassage écrit les ports documentés des équipements de l dans la
	// feuille que rend feuille, demandée à la première ligne ; rend le
	// nombre de lignes écrites.
	brassage := func(feuille func() *classeur.Feuille, l []Equipement) (int, error) {
		n := 0
		var f *classeur.Feuille
		for _, e := range l {
			if e.Ports == 0 {
				continue
			}
			ports, err := PortsDe(ctx, d, e)
			if err != nil {
				return n, err
			}
			for _, p := range ports {
				if p.Libelle == "" && p.Connecteur == "" && p.Mode == "" && p.ReseauID == 0 && p.Avant.Vide() && p.Arriere.Vide() {
					continue
				}
				if n == 0 {
					f = feuille()
					f.Vide()
					f.Textes(classeur.Entete, t("sitedoc.field.equipment"), t("sitedoc.export.port"), t("sitedoc.field.label"), t("sitedoc.field.connector"), t("sitedoc.field.mode"),
						t("sitedoc.field.network"), t("sitedoc.field.plugged"), t("sitedoc.export.port"), t("sitedoc.face.arriere"), t("sitedoc.export.port"))
				}
				connecteur, mode := "", ""
				if p.Connecteur != "" {
					connecteur = strings.ToUpper(p.Connecteur)
				}
				if p.Mode != "" {
					mode = t("sitedoc.mode." + p.Mode)
				}
				avant, portAvant := lienTexte(p.Avant, t)
				arriere, portArriere := lienTexte(p.Arriere, t)
				f.Ligne(classeur.T(e.Nom), classeur.N(p.Numero), classeur.T(p.Libelle), classeur.T(connecteur), classeur.T(mode), classeur.T(nomReseau[p.ReseauID]),
					classeur.T(avant), classeur.T(portAvant), classeur.T(arriere), classeur.T(portArriere))
				n++
			}
		}
		return n, nil
	}
	var horsBaie []Equipement
	for _, e := range equipements {
		if e.BaieID == 0 {
			horsBaie = append(horsBaie, e)
		}
	}
	for _, b := range baies {
		f := c.Feuille(t("sitedoc.field.rack")+" "+b.Nom, 24, 28, 22, 16, 22, 22, 26, 8, 26, 8)
		sommaire(f, classeur.T(strconv.Itoa(b.Hauteur)+"U"), classeur.T(b.Emplacement))
		retour(f)
		f.Ligne(classeur.Cellule{Texte: b.Nom, Style: classeur.Titre})
		f.Textes(classeur.Normal, t("sitedoc.field.location"), b.Emplacement)
		f.Textes(classeur.Normal, t("sitedoc.field.note"), b.Note)
		f.Vide()
		f.Textes(classeur.Entete, "U", t("sitedoc.field.equipment"), t("sitedoc.field.type"), t("sitedoc.field.brand"), t("sitedoc.field.model"), t("sitedoc.field.serial"), t("sitedoc.field.address"))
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
	unites:
		for u := b.Hauteur; u >= 1; u-- {
			for _, e := range dedans {
				if u >= e.PositionU && u <= e.HautU() {
					f.Ligne(classeur.N(u), classeur.T(e.Nom), classeur.T(t("sitedoc.type."+e.Genre())), classeur.T(e.Marque), classeur.T(e.Modele), classeur.T(e.NumeroSerie), classeur.T(e.Adresse))
					continue unites
				}
			}
			for _, x := range reserves {
				if u >= x.PositionU && u <= x.PositionU+x.HauteurU-1 {
					f.Ligne(classeur.N(u), classeur.T(x.Libelle), classeur.Cellule{Texte: t("sitedoc.export.reserved"), Style: classeur.Discret})
					continue unites
				}
			}
			f.Ligne(classeur.N(u))
		}
		if _, err := brassage(func() *classeur.Feuille { return f }, dedans); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	var ailleurs *classeur.Feuille
	n, err := brassage(func() *classeur.Feuille {
		ailleurs = c.Feuille(t("sitedoc.export.patching_elsewhere"), 24, 8, 28, 10, 12, 22, 26, 8, 26, 8)
		retour(ailleurs)
		return ailleurs
	}, horsBaie)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if ailleurs != nil {
		sommaire(ailleurs, classeur.N(n))
	}

	var b bytes.Buffer
	if err := c.Ecrire(&b); err != nil {
		erreurInterne(w, r, err)
		return
	}
	noter(ctx, d, app.UtilisateurDe(ctx), "journal.site_exported", s.Nom, s)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+nomFichier(s.Nom)+"-"+time.Now().Format("2006-01-02")+`.xlsx"`)
	w.Header().Set("Content-Length", strconv.Itoa(b.Len()))
	w.Write(b.Bytes())
}
