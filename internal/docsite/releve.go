package docsite

import (
	"context"
	"encoding/hex"
	"net/netip"
	"regexp"
	"slices"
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
	oubliees, err := adressesOubliees(ctx, d, r.ID)
	if err != nil {
		return releve{}, err
	}
	for _, h := range x.Hotes {
		// Oubliée depuis ce relevé : elle ne revient que revue par un autre.
		if le, ok := oubliees[h.IP]; ok && le >= x.Le {
			continue
		}
		x := Hote{IP: h.IP, MAC: h.MAC, Fabricant: h.Fabricant, Nom: h.Nom, Ports: ports[h.IP], Description: h.Description, Genre: h.Genre}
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

// adressesOubliees rend les adresses écartées du réseau et leur date.
func adressesOubliees(ctx context.Context, d *app.Deps, reseauID int64) (map[string]int64, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT adresse, oublie_le FROM site_adresses_oubliees WHERE reseau_id = ?`, reseauID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int64{}
	for rows.Next() {
		var a string
		var le int64
		if err := rows.Scan(&a, &le); err != nil {
			return nil, err
		}
		m[a] = le
	}
	return m, rows.Err()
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
	// Fabricants de réseau : sur un site, leurs équipements gérés sont
	// d'abord des switches. Le type reste modifiable sur la fiche.
	{"cisco", "switch"}, {"netgear", "switch"}, {"hewlett packard enterprise", "switch"}, {"aruba", "switch"}, {"juniper", "switch"},
	{"extreme networks", "switch"}, {"brocade", "switch"}, {"allied telesis", "switch"}, {"arista", "switch"},
}

// suffixesMarque : formes sociales et mots creux retirés du nom d'un
// fabricant tel que le registre le donne.
var suffixesMarque = []string{"co.", "co", "ltd.", "ltd", "inc.", "inc", "ab", "corp.", "corp", "corporation", "limited", "llc", "gmbh",
	"ag", "s.a.", "sa", "bv", "technology", "technologies", "communications", "systems", "digital", "international", "electronics", "networks"}

// marquesConnues : fabricants dont le nom d'usage n'est pas le début de
// leur raison sociale.
var marquesConnues = []struct{ motif, marque string }{
	{"hikvision", "Hikvision"}, {"dahua", "Dahua"}, {"hewlett packard", "HPE"}, {"tp-link", "TP-Link"}, {"american power conversion", "APC"},
}

// marqueCourte rend le nom d'usage d'un fabricant : « Axis » pour « Axis
// Communications AB », « Cisco » pour « Cisco Systems, Inc ».
func marqueCourte(fabricant string) string {
	f := strings.ToLower(fabricant)
	for _, m := range marquesConnues {
		if strings.Contains(f, m.motif) {
			return m.marque
		}
	}
	mots := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(fabricant))
	for len(mots) > 1 && slices.Contains(suffixesMarque, strings.ToLower(mots[len(mots)-1])) {
		mots = mots[:len(mots)-1]
	}
	return strings.Join(mots, " ")
}

var groupeAnnonce = regexp.MustCompile(` Group \d+$`)

// modeleAnnonce tire un modèle de ce que l'hôte dit de lui. Son nom de
// service finit souvent par son adresse MAC (« ACME M100 - 00005E005301 »)
// et commence par sa marque, déjà sur la fiche ; la description SNMP d'un
// équipement réseau est une phrase, dont le début suffit.
func modeleAnnonce(description, marque, genre string) string {
	d := description
	if k := strings.LastIndex(d, " - "); k > 0 {
		fin := strings.NewReplacer(":", "", "-", "").Replace(d[k+3:])
		if _, err := hex.DecodeString(fin); err == nil && len(fin) == 12 {
			d = strings.TrimSpace(d[:k])
		}
	}
	d = groupeAnnonce.ReplaceAllString(d, "")
	if genre == "reseau" {
		segments := strings.Split(d, ",")
		d = strings.TrimSpace(segments[0])
		if strings.HasSuffix(d, "IOS Software") && len(segments) > 1 {
			d = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.Split(segments[1], "(")[0]), "Software"))
		}
	}
	if m := strings.Fields(marque); len(m) > 0 {
		if debut, reste, ok := strings.Cut(d, " "); ok && strings.EqualFold(debut, m[0]) {
			d = strings.TrimSpace(reste)
		} else if debut, reste, ok := strings.Cut(d, "-"); ok && strings.EqualFold(debut, m[0]) {
			d = reste
		}
	}
	return d
}

var nomMachinal = regexp.MustCompile(`^[0-9A-Fa-f]{12}$`)

// nomDuReleve écarte un nom d'hôte qui n'est que l'adresse MAC.
func nomDuReleve(nom string) string {
	if nomMachinal.MatchString(nom) {
		return ""
	}
	return nom
}

// typeDuReleve rend le type que laissent deviner, dans l'ordre : ce que
// le boîtier a reconnu de l'hôte, son fabricant, ses ports ouverts. Un
// flux RTSP est une caméra, un partage de fichiers ou un bureau à
// distance un serveur ; un équipement qui répond en SNMP est un switch,
// sauf si sa description dit autre chose.
func typeDuReleve(fabricant string, ports []int, genre, description string) string {
	switch genre {
	case "camera":
		return "camera"
	case "reseau":
		d := strings.ToLower(description)
		switch {
		case strings.Contains(d, "firewall"):
			return "pare-feu"
		case strings.Contains(d, "router"):
			return "routeur"
		case strings.Contains(d, "ups") || strings.Contains(d, "uninterruptible"):
			return "onduleur"
		case strings.Contains(d, "printer") || strings.Contains(d, "jetdirect"):
			return "autre"
		}
		return "switch"
	}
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
