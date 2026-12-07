package docsite

import (
	"context"
	"encoding/hex"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/oui"
	"github.com/Ops-Lorva/relais/internal/outils"
)

// releve est le dernier relevé d'un réseau : le scan qu'un boîtier du
// site a mené sur son sous-réseau, lancé à la demande.
type releve struct {
	Existe             bool
	Hotes              []Hote
	Le                 int64
	BoitierID          int64
	Boitier, Execution string
	// PortsLe : date de la dernière analyse des ports, 0 sans analyse.
	PortsLe int64
}

// Chemin rend l'adresse du résultat du scan.
func (v releve) Chemin() string {
	return "/devices/" + strconv.FormatInt(v.BoitierID, 10) + "/tools/runs/" + v.Execution
}

// relevable dit si le sous-réseau de r se prête à un relevé : IPv4, d'un
// /22 au plus.
func relevable(r Reseau) bool {
	p, err := netip.ParsePrefix(r.SousReseau)
	return err == nil && p.Addr().Is4() && p.Bits() >= outils.PrefixeScanMin
}

// lireReleve rend le dernier relevé du réseau r, vide s'il n'y en a pas.
func lireReleve(ctx context.Context, d *app.Deps, r Reseau) (releve, error) {
	if !relevable(r) {
		return releve{}, nil
	}
	x, ok, err := outils.DernierReleve(ctx, d, r.SiteID, r.SousReseau)
	if err != nil || !ok {
		return releve{}, err
	}
	v := releve{Existe: true, Le: x.Le, BoitierID: x.BoitierID, Boitier: x.Boitier, Execution: x.Execution}
	ports := map[string][]int{}
	if a, ok, err := outils.DerniersPorts(ctx, d, r.SiteID, r.SousReseau); err != nil {
		return releve{}, err
	} else if ok {
		v.PortsLe = a.Le
		for _, h := range a.Hotes {
			ports[h.IP] = h.Ports
		}
	}
	for _, h := range x.Hotes {
		x := Hote{IP: h.IP, MAC: h.MAC, Fabricant: h.Fabricant, Nom: h.Nom, Ports: ports[h.IP], Description: h.Description}
		if x.Fabricant == "" {
			// La base du scanner du boîtier date ; le registre du hub complète.
			x.Fabricant = oui.Fabricant(x.MAC)
		}
		v.Hotes = append(v.Hotes, x)
	}
	// Dans un relevé mené sur un réseau du boîtier, tout hôte a une MAC
	// sauf le boîtier lui-même, que le scanner liste sans : le seul hôte
	// sans MAC parmi d'autres qui en ont une.
	sans := -1
	for k, h := range v.Hotes {
		if h.MAC == "" {
			if sans >= 0 {
				return v, nil
			}
			sans = k
		}
	}
	if sans >= 0 && len(v.Hotes) > 1 {
		v.Hotes[sans].Boitier, v.Hotes[sans].Nom = true, v.Boitier
	}
	return v, nil
}

// boitierChoix est un boîtier du site, en ligne, qui peut mener un relevé.
type boitierChoix struct {
	ID  int64
	Nom string
}

func boitiersEnLigne(ctx context.Context, d *app.Deps, siteID int64) ([]boitierChoix, error) {
	if d.Agents == nil {
		return nil, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []boitierChoix
	for rows.Next() {
		var b boitierChoix
		if err := rows.Scan(&b.ID, &b.Nom); err != nil {
			return nil, err
		}
		if d.Agents.EnLigne(b.ID) {
			l = append(l, b)
		}
	}
	return l, rows.Err()
}

// typesParFabricant : fabricants qui ne font qu'une sorte d'équipement,
// reconnus dans le nom lu par le relevé (en minuscules).
var typesParFabricant = []struct{ motif, typ string }{
	{"axis communications", "camera"}, {"hikvision", "camera"}, {"dahua", "camera"}, {"hanwha", "camera"},
	{"vivotek", "camera"}, {"mobotix", "camera"}, {"avigilon", "camera"}, {"uniview", "camera"},
	{"arecont", "camera"}, {"pelco", "camera"}, {"geovision", "camera"}, {"reolink", "camera"}, {"amcrest", "camera"},
	{"american power conversion", "onduleur"},
}

// modeleAnnonce tire un modèle du nom annoncé par l'hôte : ce nom finit
// souvent par son adresse MAC (« ACME M100 - 00005E005301 »), qui n'en
// fait pas partie.
func modeleAnnonce(description string) string {
	if k := strings.LastIndex(description, " - "); k > 0 {
		fin := strings.NewReplacer(":", "", "-", "").Replace(description[k+3:])
		if _, err := hex.DecodeString(fin); err == nil && len(fin) == 12 {
			return strings.TrimSpace(description[:k])
		}
	}
	return description
}

// typeDuReleve rend le type que le fabricant puis les ports ouverts
// laissent deviner : un flux RTSP est une caméra, un partage de fichiers
// ou un bureau à distance un serveur.
func typeDuReleve(fabricant string, ports []int) string {
	if t := typeDuFabricant(fabricant); t != "autre" {
		return t
	}
	for _, p := range ports {
		if p == 554 || p == 8554 {
			return "camera"
		}
	}
	for _, p := range ports {
		if p == 445 || p == 3389 {
			return "serveur"
		}
	}
	return "autre"
}

// typeDuFabricant rend le type d'équipement que le fabricant laisse
// deviner, « autre » quand il fait de tout.
func typeDuFabricant(fabricant string) string {
	f := strings.ToLower(fabricant)
	for _, x := range typesParFabricant {
		if strings.Contains(f, x.motif) {
			return x.typ
		}
	}
	return "autre"
}
