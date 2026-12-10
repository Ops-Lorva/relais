package docsite

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// PlanMax is the largest number of addresses for which a network's page
// draws the map, address by address (a /22).
const PlanMax = 1024

// States of an address, from strongest to weakest.
const (
	EtatPasserelle = "passerelle"
	EtatEquipement = "equipement"
	EtatReservee   = "reservee"
	EtatVue        = "vue"
	EtatBoitier    = "boitier" // the box that ran the survey
	EtatDHCP       = "dhcp"
	EtatLibre      = "libre"
)

// Reservation is a reserved address of a network.
type Reservation struct {
	ID               int64
	Adresse, Libelle string
}

// Reservations returns the network's current reservations.
func Reservations(ctx context.Context, d *app.Deps, reseauID int64) ([]Reservation, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, adresse, libelle FROM site_reservations WHERE reseau_id = ? AND retire_le IS NULL`, reseauID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Reservation
	for rows.Next() {
		var x Reservation
		if err := rows.Scan(&x.ID, &x.Adresse, &x.Libelle); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	return l, rows.Err()
}

// reservationsDuSite returns the current reservations, per network of the
// site.
func reservationsDuSite(ctx context.Context, d *app.Deps, siteID int64) (map[int64][]Reservation, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT v.reseau_id, v.id, v.adresse, v.libelle FROM site_reservations v
		JOIN site_reseaux r ON r.id = v.reseau_id WHERE r.site_id = ? AND r.retire_le IS NULL AND v.retire_le IS NULL`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64][]Reservation{}
	for rows.Next() {
		var reseau int64
		var x Reservation
		if err := rows.Scan(&reseau, &x.ID, &x.Adresse, &x.Libelle); err != nil {
			return nil, err
		}
		m[reseau] = append(m[reseau], x)
	}
	return m, rows.Err()
}

// ReserveMax: the largest number of addresses reserved at once.
const ReserveMax = 256

// reserver reserves nombre consecutive addresses in r's subnet, starting
// at adresse, under the same label. The network address and the
// broadcast address cannot be reserved. In a series, addresses already
// reserved or held by a sheet are skipped.
func reserver(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, r Reseau, adresse, libelle string, nombre int) error {
	p, err := netip.ParsePrefix(r.SousReseau)
	if err != nil {
		return ErrSaisie{"sitedoc.error.reserve_subnet"}
	}
	a, err := netip.ParseAddr(strings.TrimSpace(adresse))
	if err != nil || !p.Contains(a) {
		return ErrSaisie{"sitedoc.error.reserve"}
	}
	if nombre < 1 || nombre > ReserveMax {
		return ErrSaisie{"sitedoc.error.reserve_count"}
	}
	p = p.Masked()
	var serie []netip.Addr
	for x, k := a, 0; k < nombre; x, k = x.Next(), k+1 {
		if !x.IsValid() || !p.Contains(x) || (p.Addr().Is4() && p.Bits() < 31 && (x == p.Addr() || !p.Contains(x.Next()))) {
			return ErrSaisie{"sitedoc.error.reserve"}
		}
		serie = append(serie, x)
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant, faites := time.Now().Unix(), 0
	for _, x := range serie {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM site_reservations WHERE reseau_id = ? AND adresse = ? AND retire_le IS NULL)
			+ (SELECT COUNT(*) FROM site_equipements WHERE site_id = ? AND adresse = ? AND retire_le IS NULL AND ? > 1)`,
			r.ID, x.String(), s.ID, x.String(), nombre).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO site_reservations (reseau_id, adresse, libelle, cree_le) VALUES (?, ?, ?, ?)`,
			r.ID, x.String(), strings.TrimSpace(libelle), maintenant); err != nil {
			return err
		}
		faites++
	}
	if faites == 0 {
		return ErrSaisie{"sitedoc.error.reserved"}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	quoi := a.String()
	if nombre > 1 {
		quoi += " – " + serie[len(serie)-1].String() + " (" + strconv.Itoa(faites) + ")"
	}
	noter(ctx, d, u, "journal.site_address_reserved", quoi+" · "+r.Nom, s)
	return nil
}

// liberer removes reservation id from network r.
func liberer(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, r Reseau, id int64) error {
	var adresse string
	if err := d.DB.QueryRowContext(ctx, `SELECT adresse FROM site_reservations WHERE id = ? AND reseau_id = ? AND retire_le IS NULL`, id, r.ID).Scan(&adresse); err != nil {
		return ErrIntrouvable
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_reservations SET retire_le = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_address_released", adresse+" · "+r.Nom, s)
	return nil
}

// Hote is an address surveyed on the network by a box of the site.
type Hote struct {
	IP, MAC, Fabricant, Nom string
	// Boitier: the address is that of the box that ran the survey.
	Boitier bool
	// Ports: open TCP ports, read by the last port scan.
	Ports []int
	// Description: the name the host announces on the network, often its
	// model.
	Description string
	// Genre: "camera" or "reseau" when the box has recognised it.
	Genre string
}

// portsTexte writes a list of ports, "22, 80, 443".
func portsTexte(l []int) string {
	t := make([]string, len(l))
	for k, p := range l {
		t[k] = strconv.Itoa(p)
	}
	return strings.Join(t, ", ")
}

// PortsTexte returns the address's open ports, as text.
func (a Adresse) PortsTexte() string { return portsTexte(a.Ports) }

// memeMAC compares two MAC addresses, whatever their notation.
func memeMAC(a, b string) bool {
	x, err1 := net.ParseMAC(a)
	y, err2 := net.ParseMAC(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// Adresse is an address of a network and what holds it.
type Adresse struct {
	Adresse string
	Etat    string
	// Nom: the device or the reservation's label.
	Nom                         string
	EquipementID, ReservationID int64
	// Vue: surveyed by a box; MAC, Fabricant: what it read of it.
	Vue            bool
	MAC, Fabricant string
	// MACFiche: the MAC entered on the device's sheet.
	MACFiche    string
	Description string
	Genre       string
	Ports       []int
	ip          netip.Addr
}

// MACAffichee returns the sheet's MAC, in upper case like the survey's;
// without a sheet or without an entered MAC, the one the box read.
func (a Adresse) MACAffichee() string {
	if a.MACFiche != "" {
		return strings.ToUpper(a.MACFiche)
	}
	return a.MAC
}

// MACAutre says that the survey read at this address a MAC other than the
// sheet's: another device answers there.
func (a Adresse) MACAutre() bool {
	return a.Vue && a.MACFiche != "" && a.MAC != "" && !memeMAC(a.MACFiche, a.MAC)
}

// Occupation is the occupancy of a network. Zero total: subnet not filled
// in or IPv6, the occupancy cannot be computed.
type Occupation struct {
	// Total: usable addresses; Prises: gateway, devices and reservations;
	// Vues: surveyed without being documented; DHCP: addresses of the DHCP
	// range still free.
	Total, Prises, Vues, DHCP, Libres int
	// Connues: the taken addresses, in order; Releve: the addresses seen
	// without being documented.
	Connues, Releve []Adresse
	// Plan: every address of the subnet, if it has PlanMax at most.
	Plan []Adresse
}

// Pct returns the share of n in the total, in percent (0 without a total).
func (o Occupation) pct(n int) float64 {
	if o.Total == 0 {
		return 0
	}
	return float64(n) * 100 / float64(o.Total)
}

// PctPrises and PctDHCP: widths of the segments of the occupancy bar.
func (o Occupation) PctPrises() float64 { return o.pct(o.Prises) }
func (o Occupation) PctVues() float64   { return o.pct(o.Vues) }
func (o Occupation) PctDHCP() float64   { return o.pct(o.DHCP) }

// Charge returns the rounded occupancy rate, in percent.
func (o Occupation) Charge() int { return int(o.pct(o.Prises+o.Vues) + 0.5) }

// Occupees returns the number of addresses taken or seen.
func (o Occupation) Occupees() int { return o.Prises + o.Vues }

func v4(a netip.Addr) uint32 { b := a.As4(); return binary.BigEndian.Uint32(b[:]) }

// Occuper computes the occupancy of network r from its gateway, the
// site's devices whose address is in its subnet, its reservations and
// the addresses surveyed by a box.
func Occuper(r Reseau, equipements []Equipement, reservations []Reservation, vus []Hote) Occupation {
	o := Occupation{Total: r.Adresses()}
	p, err := netip.ParsePrefix(r.SousReseau)
	if err != nil {
		return o
	}
	prises := map[netip.Addr]Adresse{}
	poser := func(s string, x Adresse) {
		a, err := netip.ParseAddr(s)
		if err != nil || !p.Contains(a) {
			return
		}
		if _, deja := prises[a]; deja {
			return
		}
		x.Adresse, x.ip = a.String(), a
		prises[a] = x
	}
	poser(r.Passerelle, Adresse{Etat: EtatPasserelle})
	for _, e := range equipements {
		for _, adresse := range e.Adresses() {
			if a, err := netip.ParseAddr(adresse); err == nil {
				if x, deja := prises[a]; deja && x.Etat == EtatPasserelle {
					// The gateway documented as a device: the gateway state is kept, with
					// the device's name and link.
					if x.EquipementID == 0 {
						x.Nom, x.EquipementID, x.MACFiche = e.NomSur(adresse), e.ID, e.MAC
						prises[a] = x
					}
					continue
				}
			}
			poser(adresse, Adresse{Etat: EtatEquipement, Nom: e.NomSur(adresse), EquipementID: e.ID, MACFiche: e.MAC})
		}
	}
	for _, v := range reservations {
		if a, err := netip.ParseAddr(v.Adresse); err == nil {
			if x, deja := prises[a]; deja {
				x.ReservationID = v.ID
				if x.Nom == "" {
					x.Nom = v.Libelle
				}
				prises[a] = x
				continue
			}
		}
		poser(v.Adresse, Adresse{Etat: EtatReservee, Nom: v.Libelle, ReservationID: v.ID})
	}
	for _, h := range vus {
		a, err := netip.ParseAddr(h.IP)
		if err != nil || !p.Contains(a) {
			continue
		}
		x, deja := prises[a]
		if !deja {
			x = Adresse{Adresse: a.String(), Etat: EtatVue, Nom: h.Nom, ip: a}
			if h.Boitier {
				x.Etat = EtatBoitier
			}
		}
		// An address seen with the MAC of a sheet is another address of the
		// same device (a router in each network): it is documented by that
		// sheet.
		if x.EquipementID == 0 && h.MAC != "" && (x.Etat == EtatVue || x.Etat == EtatPasserelle) {
			if k := slices.IndexFunc(equipements, func(e Equipement) bool { return memeMAC(e.MAC, h.MAC) }); k >= 0 {
				x.Nom, x.EquipementID, x.MACFiche = equipements[k].Nom, equipements[k].ID, equipements[k].MAC
				if x.Etat == EtatVue {
					x.Etat = EtatEquipement
				}
			}
		}
		x.Vue, x.MAC, x.Fabricant, x.Ports, x.Description, x.Genre = true, h.MAC, h.Fabricant, h.Ports, h.Description, h.Genre
		prises[a] = x
	}
	for _, x := range prises {
		if x.Etat == EtatVue {
			o.Releve = append(o.Releve, x)
			o.Vues++
			continue
		}
		o.Connues = append(o.Connues, x)
		// The gateway seen and without a sheet is also offered in the survey:
		// it is a device to document like the others.
		if x.Etat == EtatPasserelle && x.Vue && x.EquipementID == 0 {
			o.Releve = append(o.Releve, x)
		}
	}
	sort.Slice(o.Connues, func(i, j int) bool { return o.Connues[i].ip.Less(o.Connues[j].ip) })
	sort.Slice(o.Releve, func(i, j int) bool { return o.Releve[i].ip.Less(o.Releve[j].ip) })
	o.Prises = len(o.Connues)
	if o.Total == 0 {
		return o
	}
	debut, errD := netip.ParseAddr(r.DHCPDebut)
	fin, errF := netip.ParseAddr(r.DHCPFin)
	dhcp := errD == nil && errF == nil && debut.Is4() && fin.Is4()
	if dhcp {
		o.DHCP = int(v4(fin)-v4(debut)) + 1
		for a := range prises {
			if !a.Less(debut) && !fin.Less(a) {
				o.DHCP--
			}
		}
	}
	o.Libres = max(o.Total-o.Prises-o.Vues-o.DHCP, 0)
	if o.Total > PlanMax {
		return o
	}
	premier, n := v4(p.Addr()), 1<<(32-p.Bits())
	de, a := 0, n
	if p.Bits() < 31 {
		de, a = 1, n-1
	}
	for k := de; k < a; k++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], premier+uint32(k))
		ip := netip.AddrFrom4(b)
		x, pris := prises[ip]
		if !pris {
			x = Adresse{Adresse: ip.String(), Etat: EtatLibre, ip: ip}
			if dhcp && !ip.Less(debut) && !fin.Less(ip) {
				x.Etat = EtatDHCP
			}
		}
		o.Plan = append(o.Plan, x)
	}
	return o
}
