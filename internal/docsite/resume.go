package docsite

import (
	"context"
	"slices"
	"sort"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Resume est ce que l'aperçu d'un site montre de sa documentation.
type Resume struct {
	Reseaux []ResumeReseau
	// Types : nombre d'équipements par genre, du plus nombreux au moins.
	Types       []ResumeType
	Equipements int
	// ADocumenter : adresses vues par les relevés et sans fiche.
	ADocumenter int
	// CheminADocumenter : le relevé du réseau qui les porte toutes, sinon la
	// liste des réseaux.
	CheminADocumenter string
	// Baies : les baies les plus chargées, vides exclues ; NbBaies, U et
	// UOccupes portent sur toutes.
	Baies                []Baie
	NbBaies, U, UOccupes int
}

// ResumeReseau est un réseau du site et sa charge.
type ResumeReseau struct {
	Reseau
	O      Occupation
	Chemin string
}

// CheminReleve mène aux adresses vues et sans fiche du réseau.
func (r ResumeReseau) CheminReleve() string { return r.Chemin + "?vue=releve" }

// ResumeType compte les équipements d'un genre.
type ResumeType struct {
	Genre  string
	Nombre int
}

// Vide dit si le site n'a encore aucune documentation.
func (r Resume) Vide() bool { return len(r.Reseaux) == 0 && r.Equipements == 0 && r.NbBaies == 0 }

// baiesMax borne les baies listées dans l'aperçu.
const baiesMax = 8

// Resumer rend le résumé de la documentation du site.
func Resumer(ctx context.Context, d *app.Deps, siteID int64) (Resume, error) {
	var r Resume
	reseaux, err := Reseaux(ctx, d, siteID)
	if err != nil {
		return r, err
	}
	equipements, err := Equipements(ctx, d, siteID)
	if err != nil {
		return r, err
	}
	reservations, err := reservationsDuSite(ctx, d, siteID)
	if err != nil {
		return r, err
	}
	base := "/sites/" + strconv.FormatInt(siteID, 10)
	for _, x := range reseaux {
		v, err := lireReleve(ctx, d, x)
		if err != nil {
			return r, err
		}
		o := Occuper(x, equipements, reservations[x.ID], v.Hotes)
		o.Plan = nil
		r.ADocumenter += o.Vues
		r.Reseaux = append(r.Reseaux, ResumeReseau{x, o, base + "/networks/" + strconv.FormatInt(x.ID, 10)})
	}
	r.CheminADocumenter = base + "/networks"
	if avec := slices.DeleteFunc(slices.Clone(r.Reseaux), func(x ResumeReseau) bool { return x.O.Vues == 0 }); len(avec) == 1 {
		r.CheminADocumenter = avec[0].CheminReleve()
	}
	n := map[string]int{}
	for _, e := range equipements {
		n[e.Genre()]++
	}
	for g, k := range n {
		r.Types = append(r.Types, ResumeType{g, k})
	}
	sort.Slice(r.Types, func(i, j int) bool {
		if r.Types[i].Nombre != r.Types[j].Nombre {
			return r.Types[i].Nombre > r.Types[j].Nombre
		}
		return r.Types[i].Genre < r.Types[j].Genre
	})
	r.Equipements = len(equipements)
	baies, err := Baies(ctx, d, siteID)
	if err != nil {
		return r, err
	}
	r.NbBaies = len(baies)
	for _, b := range baies {
		r.U += b.Hauteur
		r.UOccupes += b.Occupes
		if b.Occupes > 0 {
			r.Baies = append(r.Baies, b)
		}
	}
	sort.SliceStable(r.Baies, func(i, j int) bool { return r.Baies[i].Pct() > r.Baies[j].Pct() })
	if len(r.Baies) > baiesMax {
		r.Baies = r.Baies[:baiesMax]
	}
	return r, nil
}
