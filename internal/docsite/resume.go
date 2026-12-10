package docsite

import (
	"context"
	"slices"
	"sort"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Resume is what a site's overview shows of its documentation.
type Resume struct {
	Reseaux []ResumeReseau
	// Types: number of devices per genre, from most to least numerous.
	Types       []ResumeType
	Equipements int
	// ADocumenter: addresses seen by the surveys and without a sheet.
	ADocumenter int
	// CheminADocumenter: the survey of the network that holds them all,
	// otherwise the network list.
	CheminADocumenter string
	// Baies: the most occupied racks, empty ones excluded; NbBaies, U and
	// UOccupes cover all of them.
	Baies                []Baie
	NbBaies, U, UOccupes int
}

// ResumeReseau is a network of the site and its occupancy.
type ResumeReseau struct {
	Reseau
	O      Occupation
	Chemin string
}

// CheminReleve leads to the network's addresses seen and without a sheet.
func (r ResumeReseau) CheminReleve() string { return r.Chemin + "?vue=releve" }

// ResumeType counts the devices of a genre.
type ResumeType struct {
	Genre  string
	Nombre int
}

// Vide says whether the site has no documentation yet.
func (r Resume) Vide() bool { return len(r.Reseaux) == 0 && r.Equipements == 0 && r.NbBaies == 0 }

// baiesMax bounds the racks listed in the overview.
const baiesMax = 8

// Resumer returns the summary of the site's documentation.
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
