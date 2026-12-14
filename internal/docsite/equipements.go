package docsite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/modeles"
	"github.com/Ops-Lorva/relais/internal/oui"
)

// Types lists the device types, in form order.
var Types = []string{"switch", "routeur", "pare-feu", "borne", "serveur", "enregistreur", "camera", "panneau", "onduleur", "autre"}

// Media of a patch panel port: copper, simplex fibre (one strand) or
// duplex (a pair).
var Supports = []string{"rj45", "fibre-simplex", "fibre-duplex"}

// TypesFormulaire: the types as the form offers them.
var TypesFormulaire = []string{"switch", "routeur", "pare-feu", "borne", "serveur", "enregistreur", "camera",
	"panneau", "onduleur", "multiprise", "autre"}

// Variants of a device of type "autre".
var Variantes = []string{"multiprise"}

// TypesBaie: what can be created from a rack's view.
var TypesBaie = []string{"panneau", "multiprise", "onduleur",
	"switch", "routeur", "pare-feu", "serveur", "enregistreur", "autre"}

// TypesAModele: the types that are chosen from the template catalog.
var TypesAModele = []string{"switch", "routeur", "pare-feu", "onduleur"}

// Rackable says whether the device is offered for placement in a rack:
// neither a camera nor a Wi‑Fi access point.
func (e Equipement) Rackable() bool { return e.Type != "camera" && e.Type != "borne" }

// Connectors and Modes of a port, except on a panel.
var (
	Connecteurs = []string{"rj45", "sfp"}
	Modes       = []string{"acces", "trunk"}
)

// VarianteDuChoix returns the variant carried by the form's choice.
func VarianteDuChoix(choix string) string {
	if slices.Contains(Variantes, choix) {
		return choix
	}
	return ""
}

// TypeEtSupport splits the form's choice into type and medium; a variant
// (power strip) is of type "autre". A fibre panel chosen as a type
// ("panneau-fibre-duplex", before 970) is a panel whose ports created
// with the sheet have this medium.
func TypeEtSupport(choix string) (string, string) {
	if slices.Contains(Variantes, choix) {
		return "autre", ""
	}
	if s, ok := strings.CutPrefix(choix, "panneau-"); ok && slices.Contains(Supports, s) {
		return "panneau", s
	}
	return choix, ""
}

// Genre returns the form choice that matches the device: its type, or
// its variant.
func (e Equipement) Genre() string {
	if e.Type == "autre" && e.Variante != "" {
		return e.Variante
	}
	return e.Type
}

// PortsMax is the largest number of ports of a device.
const PortsMax = 128

// Equipement is a documented device of a site. Zero IdentifiantID: not
// attached. Identifiant, Branches: read-only (name of the credential,
// ports documented as plugged in).
type Equipement struct {
	ID, SiteID                             int64
	Nom, Type, Marque, Modele, NumeroSerie string
	// Interfaces: its logical interfaces (vlan10, LAN…) and their addresses;
	// AdressesPorts: the addresses held by its ports (Port: the number),
	// read-only. Adresse is the primary address, that of one of these lines.
	Interfaces    []Interface
	AdressesPorts []Interface
	// Support: panel, medium of the ports created with the sheet ("": RJ45).
	Support       string
	Variante      string // autre: "" or one of the Variantes
	Adresse, Note string
	MAC           string
	Ports         int
	IdentifiantID int64
	Identifiant   string
	Branches      int
	// Zero BaieID: outside any rack. Baie: its name, read-only. PositionU:
	// bottom unit; HauteurU: units occupied.
	BaieID              int64
	Baie                string
	PositionU, HauteurU int
	// ModeleRef: the catalog template chosen for it, empty if none.
	ModeleRef string
	// Slots: a modular patch panel's slots, in order (see Modular); written
	// with writeSlots only.
	Slots []Slot
}

// HautU returns the highest unit the device occupies in its rack.
func (e Equipement) HautU() int { return e.PositionU + e.HauteurU - 1 }

// Sides of a port. A patch panel has both, every other device only the
// front side.
const (
	FaceAvant   = "avant"
	FaceArriere = "arriere"
)

// Faces returns the sides of the ports of a device of this type.
func Faces(typ string) []string {
	if typ == "panneau" {
		return []string{FaceAvant, FaceArriere}
	}
	return []string{FaceAvant}
}

// Lien says what is plugged into a side of a port: the side of a port of
// another device of the site (ID, Port, Face; Nom and PortNom, the port's
// name, read-only), or free text.
type Lien struct {
	ID      int64
	Port    int
	Face    string
	Nom     string
	Texte   string
	PortNom string
}

// PortTexte returns the linked port as it is shown: its name, failing that
// its number; empty without a port.
func (l Lien) PortTexte() string {
	switch {
	case l.PortNom != "":
		return l.PortNom
	case l.Port != 0:
		return strconv.Itoa(l.Port)
	}
	return ""
}

// Vide says that nothing is plugged in.
func (l Lien) Vide() bool { return l.ID == 0 && l.Texte == "" }

// Tague says that network id is tagged on the port.
func (p Port) Tague(id int64) bool { return slices.Contains(p.Tagues, id) }

// lireTagues reads the reseaux_tagues column.
func lireTagues(s string) []int64 {
	var l []int64
	for _, x := range strings.Split(s, ",") {
		if id, err := strconv.ParseInt(x, 10, 64); err == nil && id > 0 && !slices.Contains(l, id) {
			l = append(l, id)
		}
	}
	return l
}

// ecrireTagues returns the reseaux_tagues column.
func ecrireTagues(l []int64) string {
	t := make([]string, len(l))
	for k, id := range l {
		t[k] = strconv.FormatInt(id, 10)
	}
	return strings.Join(t, ",")
}

// Port is a port of a device, with what is plugged into the front and,
// for a patch panel, into the back.
type Port struct {
	Numero   int
	Libelle  string
	ReseauID int64
	// Tagues: the port's tagged networks, in addition to ReseauID (native).
	Tagues []int64
	// Connecteur and Mode: except on a panel, "" if not filled in; Support:
	// panel, "" or one of the Supports.
	Connecteur, Mode, Support string
	// Adresse: the one the port holds, except on a panel.
	Adresse        string
	Avant, Arriere Lien
}

// lien returns the side's link.
func (p *Port) lien(face string) *Lien {
	if face == FaceArriere {
		return &p.Arriere
	}
	return &p.Avant
}

const selectionEquipements = `SELECT e.id, e.site_id, e.nom, e.type, e.marque, e.modele, e.numero_serie, e.adresse, e.mac, e.note, e.ports, e.variante, e.interfaces, e.modele_ref, e.slots,
	IFNULL((SELECT group_concat(p.numero || ' ' || p.adresse, ' ') FROM site_ports p WHERE p.equipement_id = e.id AND p.face = 'avant' AND p.adresse != '' AND p.numero <= e.ports), ''),
	IFNULL(i.id, 0), IFNULL(i.nom, ''), IFNULL(b.id, 0), IFNULL(b.nom, ''), IFNULL(e.position_u, 0), e.hauteur_u,
	(SELECT COUNT(DISTINCT p.numero) FROM site_ports p WHERE p.equipement_id = e.id AND p.numero <= e.ports AND (p.vers_equipement_id IS NOT NULL OR p.vers_texte != ''))
	FROM site_equipements e
	LEFT JOIN identifiants i ON i.id = e.identifiant_id AND i.retire_le IS NULL AND i.archive_le IS NULL
	LEFT JOIN site_baies b ON b.id = e.baie_id AND b.retire_le IS NULL
	WHERE e.retire_le IS NULL AND e.site_id = ?`

func scannerEquipement(rows interface{ Scan(...any) error }) (Equipement, error) {
	var e Equipement
	var interfaces, adressesPorts, slots string
	err := rows.Scan(&e.ID, &e.SiteID, &e.Nom, &e.Type, &e.Marque, &e.Modele, &e.NumeroSerie, &e.Adresse, &e.MAC, &e.Note, &e.Ports, &e.Variante, &interfaces, &e.ModeleRef, &slots,
		&adressesPorts, &e.IdentifiantID, &e.Identifiant, &e.BaieID, &e.Baie, &e.PositionU, &e.HauteurU, &e.Branches)
	if err == nil {
		e.Interfaces, e.AdressesPorts = lireLignes(interfaces, adressesPorts)
		e.Slots = readSlots(slots)
	}
	return e, err
}

// lireLignes reads the interfaces (JSON) and the ports' addresses
// ("number address" separated by a space), sorted by number.
func lireLignes(interfaces, adressesPorts string) ([]Interface, []Interface) {
	var l, p []Interface
	if interfaces != "" {
		_ = json.Unmarshal([]byte(interfaces), &l)
	}
	champs := strings.Fields(adressesPorts)
	for k := 0; k+1 < len(champs); k += 2 {
		if n, err := strconv.Atoi(champs[k]); err == nil {
			p = append(p, Interface{Port: n, Adresse: champs[k+1]})
		}
	}
	slices.SortFunc(p, func(a, b Interface) int { return a.Port - b.Port })
	return l, p
}

// Equipements returns the site's devices, by name.
func Equipements(ctx context.Context, d *app.Deps, siteID int64) ([]Equipement, error) {
	rows, err := d.DB.QueryContext(ctx, selectionEquipements+` ORDER BY e.nom COLLATE NOCASE, e.id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Equipement
	for rows.Next() {
		e, err := scannerEquipement(rows)
		if err != nil {
			return nil, err
		}
		scrubEquipment(ctx, &e)
		l = append(l, e)
	}
	return l, rows.Err()
}

// appliquerModele applies catalog template x to device id: its
// reference, the connector of each of its ports and, as long as it is
// not in a rack, its height. Empty ref: the device no longer has a
// template.
func appliquerModele(ctx context.Context, d *app.Deps, id int64, typ string, x modeles.Definition) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET modele_ref = ? WHERE id = ?`, x.Ref, id); err != nil {
		return err
	}
	if x.HauteurU > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET hauteur_u = ? WHERE id = ? AND baie_id IS NULL`, x.HauteurU, id); err != nil {
			return err
		}
	}
	if typ != "panneau" {
		for k, c := range x.Ports {
			if _, err := tx.ExecContext(ctx, `INSERT INTO site_ports (equipement_id, numero, face, connecteur) VALUES (?, ?, 'avant', ?)
				ON CONFLICT (equipement_id, numero, face) DO UPDATE SET connecteur = excluded.connecteur`, id, k+1, c); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// dernierPortDocumente returns the highest port number of the device that
// carries information (label, network, link, address), 0 if none.
func dernierPortDocumente(ctx context.Context, d *app.Deps, id int64) (int, error) {
	if id == 0 {
		return 0, nil
	}
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(numero), 0) FROM site_ports WHERE equipement_id = ?
		AND (libelle <> '' OR reseau_id IS NOT NULL OR reseaux_tagues <> '' OR vers_equipement_id IS NOT NULL OR vers_texte <> '' OR adresse <> '')`, id).Scan(&n)
	return n, err
}

// LireEquipement returns device id of the site; ErrIntrouvable if it is
// removed or from another site. The site must have been checked by the
// caller.
func LireEquipement(ctx context.Context, d *app.Deps, siteID, id int64) (Equipement, error) {
	return lireEquipement(ctx, d, siteID, id)
}

func lireEquipement(ctx context.Context, d *app.Deps, siteID, id int64) (Equipement, error) {
	e, err := scannerEquipement(d.DB.QueryRowContext(ctx, selectionEquipements+` AND e.id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrIntrouvable
	}
	scrubEquipment(ctx, &e)
	return e, err
}

// Charge counts, for each network, the devices whose address is in its
// subnet.
func Charge(reseaux []Reseau, equipements []Equipement) map[int64]int {
	m := map[int64]int{}
	for _, r := range reseaux {
		p, err := netip.ParsePrefix(r.SousReseau)
		if err != nil {
			continue
		}
		for _, e := range equipements {
			if a, err := netip.ParseAddr(e.Adresse); err == nil && p.Contains(a) {
				m[r.ID]++
			}
		}
	}
	return m
}

// ReseauDe returns the site's network that contains the address (the
// most specific), or an empty network.
func ReseauDe(reseaux []Reseau, adresse string) Reseau {
	var trouve Reseau
	bits := -1
	a, err := netip.ParseAddr(adresse)
	if err != nil {
		return trouve
	}
	for _, r := range reseaux {
		if p, err := netip.ParsePrefix(r.SousReseau); err == nil && p.Contains(a) && p.Bits() > bits {
			trouve, bits = r, p.Bits()
		}
	}
	return trouve
}

// completerMarques gives their brand, from the registry of MAC prefixes,
// to the devices that have a MAC address and no brand.
func completerMarques(d *app.Deps) {
	rows, err := d.DB.Query(`SELECT id, mac FROM site_equipements WHERE marque = '' AND mac != '' AND retire_le IS NULL`)
	if err != nil {
		log.Printf("docsite: marques : %v", err)
		return
	}
	marques := map[int64]string{}
	for rows.Next() {
		var id int64
		var mac string
		if rows.Scan(&id, &mac) == nil {
			if f := oui.Fabricant(mac); f != "" {
				marques[id] = f
			}
		}
	}
	rows.Close()
	for id, f := range marques {
		if _, err := d.DB.Exec(`UPDATE site_equipements SET marque = ? WHERE id = ? AND marque = ''`, f, id); err != nil {
			log.Printf("docsite: marque de l'équipement %d : %v", id, err)
		}
	}
	if len(marques) > 0 {
		log.Printf("docsite: marque complétée pour %d équipement(s)", len(marques))
	}
}

// ecrireEquipement creates (zero ID) or modifies device e; returns its id.
// On creation, the address entered becomes a line of the "Ports et
// interfaces" list, the primary one: the port of a single-port device
// (camera, access point), otherwise an unnamed interface. Modification
// leaves addresses and interfaces, which are written with the ports
// (ecrirePorts); reducing the number of ports unplugs the ones that
// disappear.
func ecrireEquipement(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement) (int64, error) {
	for _, c := range []*string{&e.Nom, &e.Marque, &e.Modele, &e.NumeroSerie, &e.Adresse, &e.MAC, &e.Note} {
		*c = strings.TrimSpace(*c)
	}
	if e.Nom == "" {
		return 0, ErrSaisie{"sitedoc.error.name"}
	}
	if !slices.Contains(Types, e.Type) || (e.Support != "" && (e.Type != "panneau" || !slices.Contains(Supports, e.Support))) {
		return 0, ErrSaisie{"sitedoc.error.type"}
	}
	if e.Variante != "" && (e.Type != "autre" || !slices.Contains(Variantes, e.Variante)) {
		return 0, ErrSaisie{"sitedoc.error.type"}
	}
	if e.Ports < 0 || e.Ports > PortsMax {
		return 0, ErrSaisie{"sitedoc.error.ports"}
	}
	if e.MAC != "" {
		m, err := net.ParseMAC(e.MAC)
		if err != nil || len(m) != 6 {
			return 0, ErrSaisie{"sitedoc.error.mac"}
		}
		e.MAC = m.String()
		if e.Marque == "" {
			e.Marque = oui.Fabricant(e.MAC)
		}
	}
	var identifiant any
	if e.IdentifiantID != 0 {
		l, err := identifiantsDuSite(ctx, d, s.ID)
		if err != nil {
			return 0, err
		}
		if !slices.ContainsFunc(l, func(c Choix) bool { return c.ID == e.IdentifiantID }) {
			return 0, ErrSaisie{"sitedoc.error.credential"}
		}
		identifiant = e.IdentifiantID
	}
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if e.ID != 0 {
		// Its NAT rules keep a router or firewall from becoming anything else.
		if !e.CarriesNAT() {
			if has, err := hasNATRules(ctx, tx, e.ID); err != nil {
				return 0, err
			} else if has {
				return 0, ErrSaisie{"sitedoc.error.nat_type"}
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE site_equipements SET nom = ?, type = ?, marque = ?, modele = ?, numero_serie = ?, mac = ?, ports = ?, identifiant_id = ?, note = ?, modifie_le = ?, variante = ?,
			slots = CASE WHEN ? = 'panneau' THEN slots ELSE '' END
			WHERE id = ? AND site_id = ? AND retire_le IS NULL`, e.Nom, e.Type, e.Marque, e.Modele, e.NumeroSerie, e.MAC, e.Ports, identifiant, e.Note, maintenant, e.Variante, e.Type, e.ID, s.ID)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrIntrouvable
		}
		if err := debrancher(ctx, tx, e.ID, e.Ports); err != nil {
			return 0, err
		}
		if err := recalerAdresse(ctx, tx, e.ID); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_equipment_updated", e.Nom, s)
		return e.ID, nil
	}
	if e.Adresse != "" {
		a, err := netip.ParseAddr(e.Adresse)
		if err != nil {
			return 0, ErrSaisie{"sitedoc.error.address"}
		}
		e.Adresse = a.String()
	}
	interfaces, err := validerInterfaces(e.Interfaces)
	if err != nil {
		return 0, err
	}
	if e.Adresse == "" {
		// Without an address entered, the first interface with an address.
		for _, i := range interfaces {
			if i.Adresse != "" {
				e.Adresse = i.Adresse
				break
			}
		}
	}
	surPort := false
	if e.Adresse != "" && !slices.ContainsFunc(interfaces, func(i Interface) bool { return i.Adresse == e.Adresse }) {
		if e.Ports == 1 || (e.Ports == 0 && (e.Type == "camera" || e.Type == "borne")) {
			e.Ports, surPort = 1, true
		} else {
			interfaces = append([]Interface{{Adresse: e.Adresse}}, interfaces...)
		}
	}
	enJSON, err := json.Marshal(interfaces)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO site_equipements (site_id, nom, type, marque, modele, numero_serie, adresse, mac, ports, identifiant_id, note, cree_le, modifie_le, interfaces, variante)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, e.Nom, e.Type, e.Marque, e.Modele, e.NumeroSerie, e.Adresse, e.MAC, e.Ports, identifiant, e.Note, maintenant, maintenant, string(enJSON), e.Variante)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if surPort {
		if _, err := tx.ExecContext(ctx, `INSERT INTO site_ports (equipement_id, numero, face, adresse) VALUES (?, 1, 'avant', ?)`, id, e.Adresse); err != nil {
			return 0, err
		}
	}
	if e.Type == "panneau" {
		if err := poserSupports(ctx, tx, id, 1, e.Ports, e.Support); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	noter(ctx, d, u, "journal.site_equipment_created", e.Nom, s)
	return id, nil
}

// saveEquipment saves device e as the sheet's form does: a model of the
// catalog of the followed brands, new for this device, gives its brand,
// model and ports (the ports documented beyond the template's stay);
// portCountGiven false keeps the current number of ports. e is left as
// resolved, for the form to show it again on an input error. A negative
// IdentifiantID is an unknown credential.
func saveEquipment(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e *Equipement, portCountGiven bool) (int64, error) {
	var ancien string
	if e.ID > 0 {
		avant, err := lireEquipement(ctx, d, s.ID, e.ID)
		if err != nil {
			return 0, err
		}
		ancien = avant.ModeleRef
		// The model was not touched: the sheet keeps its own.
		if strings.TrimSpace(e.Modele) == avant.Modele {
			e.ModeleRef = ancien
		}
		// Ports are counted in their list; the sheet keeps them. Those of a
		// modular panel are its cassettes'.
		if avant.Modular() && portCountGiven && e.Ports != avant.Ports {
			return 0, ErrSaisie{"sitedoc.error.slot_fixed"}
		}
		if !portCountGiven {
			e.Ports = avant.Ports
		}
	}
	if e.IdentifiantID < 0 {
		return 0, ErrSaisie{"sitedoc.error.credential"}
	}
	if slices.Contains(TypesAModele, e.Type) {
		ref, err := modeles.Trouver(ctx, d, e.Marque, e.Modele)
		if err != nil {
			return 0, err
		}
		if ref != "" {
			e.ModeleRef = ref
		}
	} else {
		e.ModeleRef = ""
	}
	modele := modeles.Definition{}
	if e.ModeleRef != "" && e.ModeleRef != ancien {
		x, err := modeles.Choisir(ctx, d, e.ModeleRef)
		switch {
		case errors.Is(err, modeles.ErrIntrouvable):
			return 0, ErrSaisie{"sitedoc.error.model"}
		case err != nil:
			log.Printf("docsite: modèle %s : %v", e.ModeleRef, err)
			return 0, ErrSaisie{"sitedoc.error.model_unreachable"}
		}
		modele = x
		e.Marque, e.Modele = x.Marque, x.Modele
		if x.Reference != "" {
			e.Modele = x.Reference
		}
		if len(x.Ports) > 0 {
			e.Ports = len(x.Ports)
			// Changing the template loses nothing: the ports already documented
			// beyond those of the template stay.
			n, err := dernierPortDocumente(ctx, d, e.ID)
			if err != nil {
				return 0, err
			}
			if n > e.Ports {
				e.Ports = n
			}
		}
	}
	id, err := ecrireEquipement(ctx, d, u, s, *e)
	if err == nil && e.ModeleRef != ancien {
		err = appliquerModele(ctx, d, id, e.Type, modele)
	}
	return id, err
}

// poserSupports gives the medium (empty: RJ45) to ports de..a of panel id.
func poserSupports(ctx context.Context, tx *sql.Tx, id int64, de, a int, support string) error {
	if support == "" {
		support = "rj45"
	}
	for n := de; n <= a; n++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO site_ports (equipement_id, numero, face, support) VALUES (?, ?, 'avant', ?)
			ON CONFLICT (equipement_id, numero, face) DO UPDATE SET support = excluded.support`, id, n, support); err != nil {
			return err
		}
	}
	return nil
}

// recalerAdresse keeps the primary address of device id among its lines:
// if it is no longer there, it becomes the first address of its
// interfaces, then of its ports, or nothing.
func recalerAdresse(ctx context.Context, tx *sql.Tx, id int64) error {
	var adresse, interfaces, ports string
	if err := tx.QueryRowContext(ctx, `SELECT e.adresse, e.interfaces,
		IFNULL((SELECT group_concat(p.numero || ' ' || p.adresse, ' ') FROM site_ports p WHERE p.equipement_id = e.id AND p.face = 'avant' AND p.adresse != '' AND p.numero <= e.ports), '')
		FROM site_equipements e WHERE e.id = ?`, id).Scan(&adresse, &interfaces, &ports); err != nil {
		return err
	}
	l, p := lireLignes(interfaces, ports)
	x := Equipement{Adresse: adresse, Interfaces: l, AdressesPorts: p}
	principale := x.Principale()
	if principale == adresse {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE site_equipements SET adresse = ? WHERE id = ?`, principale, id)
	return err
}

// debrancher undoes, on both sides, the links of the ports of device id
// beyond port gardes (0: all).
func debrancher(ctx context.Context, tx *sql.Tx, id int64, gardes int) error {
	if _, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL
		WHERE vers_equipement_id = ? AND vers_port > ?`, id, gardes); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL, vers_texte = ''
		WHERE equipement_id = ? AND numero > ?`, id, gardes)
	return err
}

// retirerEquipement removes the device (retire_le) and unplugs it.
func retirerEquipement(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, id int64) error {
	e, err := lireEquipement(ctx, d, s.ID, id)
	if err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET retire_le = ?, baie_id = NULL, position_u = NULL WHERE id = ? AND retire_le IS NULL`, time.Now().Unix(), id); err != nil {
		return err
	}
	if err := debrancher(ctx, tx, id, 0); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_equipment_retired", e.Nom, s)
	return nil
}

// PortsDe returns the e.Ports ports of the device, in order, undocumented
// ones included.
func PortsDe(ctx context.Context, d *app.Deps, e Equipement) ([]Port, error) {
	l := make([]Port, e.Ports)
	for k := range l {
		l[k].Numero = k + 1
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT p.numero, p.face, p.libelle, p.connecteur, p.mode, p.support, p.adresse, IFNULL(p.reseau_id, 0), p.reseaux_tagues, IFNULL(v.id, 0), IFNULL(p.vers_port, 0), IFNULL(p.vers_face, ''), IFNULL(v.nom, ''), p.vers_texte, IFNULL(v.type, ''), IFNULL(v.slots, '')
		FROM site_ports p
		LEFT JOIN site_equipements v ON v.id = p.vers_equipement_id AND v.retire_le IS NULL
		WHERE p.equipement_id = ? AND p.numero <= ?`, e.ID, e.Ports)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var face, libelle, connecteur, mode, support, adresse, tagues, versType, versSlots string
		var reseau int64
		var x Lien
		if err := rows.Scan(&n, &face, &libelle, &connecteur, &mode, &support, &adresse, &reseau, &tagues, &x.ID, &x.Port, &x.Face, &x.Nom, &x.Texte, &versType, &versSlots); err != nil {
			return nil, err
		}
		if x.ID == 0 {
			x.Port, x.Face = 0, ""
		} else if x.Port != 0 {
			x.PortNom = Equipement{Type: versType, Slots: readSlots(versSlots)}.PortName(x.Port)
		}
		p := &l[n-1]
		*p.lien(face) = x
		if face == FaceAvant {
			p.Libelle, p.ReseauID, p.Connecteur, p.Mode, p.Support, p.Adresse = libelle, reseau, connecteur, mode, support, adresse
			p.Tagues = lireTagues(tagues)
		}
	}
	return l, rows.Err()
}

// SaisiePorts is the "Ports et interfaces" list of a device as saved:
// its logical interfaces; its kept ports, in order, renumbered
// consecutively (Numero: their previous number, 0 for an added port; a
// link to a port of the device itself follows that previous number); the
// address of the line marked primary.
type SaisiePorts struct {
	Interfaces []Interface
	Ports      []Port
	Principale string
}

// ecrirePorts saves the "Ports et interfaces" list of device e: its
// interfaces, its ports and their number, its primary address. A link to
// the side of a port of another device of the site is kept on both
// sides: the other side points back, and whatever either side held
// before is unplugged. Removed ports are removed at the end of the list:
// those that followed them take their numbers, with their links.
func ecrirePorts(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement, x SaisiePorts) error {
	autres, err := Equipements(ctx, d, s.ID)
	if err != nil {
		return err
	}
	reseaux, err := Reseaux(ctx, d, s.ID)
	if err != nil {
		return err
	}
	interfaces, err := validerInterfaces(x.Interfaces)
	if err != nil {
		return err
	}
	ports := slices.Clone(x.Ports)
	if len(ports) > PortsMax {
		return ErrSaisie{"sitedoc.error.ports"}
	}
	panneau := e.Type == "panneau"
	// A modular panel's ports are its cassettes': documented, neither added
	// nor removed, of their cassette's medium.
	if e.Modular() {
		if len(ports) != e.Ports {
			return ErrSaisie{"sitedoc.error.slot_fixed"}
		}
		for k := range ports {
			if ports[k].Numero != k+1 {
				return ErrSaisie{"sitedoc.error.slot_fixed"}
			}
			x, _, _ := e.slotOf(k + 1)
			ports[k].Support = x.Medium
		}
	}
	vues := map[string]bool{}
	for _, i := range interfaces {
		if i.Adresse != "" {
			vues[i.Adresse] = true
		}
	}
	// Previous number → new number, for the device's links to itself.
	nouveau := map[int]int{}
	for k, p := range ports {
		if p.Numero > 0 {
			nouveau[p.Numero] = k + 1
		}
	}
	var adressesPorts []Interface
	for k := range ports {
		p := &ports[k]
		p.Numero = k + 1
		if (p.Connecteur != "" && !slices.Contains(Connecteurs, p.Connecteur)) || (p.Mode != "" && !slices.Contains(Modes, p.Mode)) ||
			(p.Support != "" && !slices.Contains(Supports, p.Support)) {
			return ErrSaisie{"sitedoc.error.port"}
		}
		if panneau {
			p.Connecteur, p.Mode, p.Adresse = "", "", ""
		} else {
			p.Support = ""
		}
		if p.Adresse = strings.TrimSpace(p.Adresse); p.Adresse != "" {
			a, err := netip.ParseAddr(p.Adresse)
			if err != nil {
				return ErrSaisie{"sitedoc.error.address"}
			}
			p.Adresse = a.String()
			if vues[p.Adresse] {
				return ErrSaisie{"sitedoc.error.address_twice"}
			}
			vues[p.Adresse] = true
			adressesPorts = append(adressesPorts, Interface{Port: p.Numero, Adresse: p.Adresse})
		}
		if p.ReseauID != 0 && !slices.ContainsFunc(reseaux, func(r Reseau) bool { return r.ID == p.ReseauID }) {
			return ErrSaisie{"sitedoc.error.network"}
		}
		// Tagged: networks of the site, without the native one or duplicates;
		// none on a panel.
		tagues := p.Tagues
		p.Tagues = nil
		for _, id := range tagues {
			if !slices.ContainsFunc(reseaux, func(r Reseau) bool { return r.ID == id }) {
				return ErrSaisie{"sitedoc.error.network"}
			}
			if !panneau && id != p.ReseauID && !slices.Contains(p.Tagues, id) {
				p.Tagues = append(p.Tagues, id)
			}
		}
		for _, face := range Faces(e.Type) {
			l := p.lien(face)
			l.Texte = strings.TrimSpace(l.Texte)
			if l.ID == 0 {
				continue
			}
			l.Texte = ""
			if l.ID == e.ID {
				n, ok := nouveau[l.Port]
				if !ok || !slices.Contains(Faces(e.Type), l.Face) || (n == p.Numero && l.Face == face) {
					return ErrSaisie{"sitedoc.error.link"}
				}
				l.Port = n
				continue
			}
			k := slices.IndexFunc(autres, func(a Equipement) bool { return a.ID == l.ID })
			if k < 0 || l.Port < 1 || l.Port > autres[k].Ports || !slices.Contains(Faces(autres[k].Type), l.Face) {
				return ErrSaisie{"sitedoc.error.link"}
			}
		}
	}
	principale := ""
	if a, err := netip.ParseAddr(strings.TrimSpace(x.Principale)); err == nil {
		principale = a.String()
	}
	principale = Equipement{Adresse: principale, Interfaces: interfaces, AdressesPorts: adressesPorts}.Principale()
	enJSON, err := json.Marshal(interfaces)
	if err != nil {
		return err
	}

	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// libere undoes the link held by side (eq, n, face), on it and on the
	// other end.
	libere := func(eq int64, n int, face string) error {
		if _, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL
			WHERE vers_equipement_id = ? AND vers_port = ? AND vers_face = ?`, eq, n, face); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL
			WHERE equipement_id = ? AND numero = ? AND face = ?`, eq, n, face)
		return err
	}
	const poser = `INSERT INTO site_ports (equipement_id, numero, face, libelle, reseau_id, vers_texte, connecteur, mode, adresse, support, reseaux_tagues) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET libelle = excluded.libelle, reseau_id = excluded.reseau_id, vers_texte = excluded.vers_texte,
		connecteur = excluded.connecteur, mode = excluded.mode, adresse = excluded.adresse, support = excluded.support, reseaux_tagues = excluded.reseaux_tagues`
	const relier = `INSERT INTO site_ports (equipement_id, numero, face, vers_equipement_id, vers_port, vers_face) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET vers_equipement_id = excluded.vers_equipement_id,
		vers_port = excluded.vers_port, vers_face = excluded.vers_face, vers_texte = ''`
	for _, p := range ports {
		for _, face := range Faces(e.Type) {
			l := *p.lien(face)
			if err := libere(e.ID, p.Numero, face); err != nil {
				return err
			}
			libelle, reseau, connecteur, mode, adresse, support, tagues := "", any(nil), "", "", "", "", ""
			if face == FaceAvant {
				libelle, connecteur, mode, adresse, support, tagues = strings.TrimSpace(p.Libelle), p.Connecteur, p.Mode, p.Adresse, p.Support, ecrireTagues(p.Tagues)
				if p.ReseauID != 0 {
					reseau = p.ReseauID
				}
			}
			if _, err := tx.ExecContext(ctx, poser, e.ID, p.Numero, face, libelle, reseau, l.Texte, connecteur, mode, adresse, support, tagues); err != nil {
				return err
			}
			if l.ID == 0 {
				continue
			}
			if err := libere(l.ID, l.Port, l.Face); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, relier, e.ID, p.Numero, face, l.ID, l.Port, l.Face); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, relier, l.ID, l.Port, l.Face, e.ID, p.Numero, face); err != nil {
				return err
			}
		}
	}
	// Beyond the last kept port: nothing plugged in or entered any more.
	if err := debrancher(ctx, tx, e.ID, len(ports)); err != nil {
		return err
	}
	if len(ports) < e.Ports {
		if _, err := tx.ExecContext(ctx, `UPDATE site_ports SET libelle = '', reseau_id = NULL, connecteur = '', mode = '', adresse = '', support = '', reseaux_tagues = ''
			WHERE equipement_id = ? AND numero > ?`, e.ID, len(ports)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET ports = ?, interfaces = ?, adresse = ?, modifie_le = ? WHERE id = ?`,
		len(ports), string(enJSON), principale, time.Now().Unix(), e.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_equipment_ports", e.Nom, s)
	return nil
}

// Interface is a logical interface of a device (VLAN interface, router
// leg) or, read-only, the address of one of its ports (Port: its number).
type Interface struct {
	Nom     string `json:"nom"`
	Libelle string `json:"libelle,omitempty"`
	Adresse string `json:"adresse"`
	Port    int    `json:"-"`
}

// interfacesMax bounds the interfaces of a sheet.
const interfacesMax = 64

// validerInterfaces cleans up the interfaces entered: lines without name
// or address and duplicates are discarded, addresses formatted; an
// address serves only once.
func validerInterfaces(saisie []Interface) ([]Interface, error) {
	l := []Interface{}
	for _, i := range saisie {
		i.Nom, i.Libelle, i.Adresse, i.Port = strings.TrimSpace(i.Nom), strings.TrimSpace(i.Libelle), strings.TrimSpace(i.Adresse), 0
		if i.Nom == "" && i.Adresse == "" {
			continue
		}
		if len(i.Nom) > 60 || len(i.Libelle) > 80 {
			return nil, ErrSaisie{"sitedoc.error.interface"}
		}
		if i.Adresse != "" {
			a, err := netip.ParseAddr(i.Adresse)
			if err != nil {
				return nil, ErrSaisie{"sitedoc.error.address"}
			}
			i.Adresse = a.String()
		}
		if slices.Contains(l, i) {
			continue
		}
		if i.Adresse != "" && slices.ContainsFunc(l, func(x Interface) bool { return x.Adresse == i.Adresse }) {
			return nil, ErrSaisie{"sitedoc.error.address_twice"}
		}
		l = append(l, i)
	}
	if len(l) > interfacesMax {
		return nil, ErrSaisie{"sitedoc.error.interface"}
	}
	return l, nil
}

// Lignes returns the device's lines with an address: its interfaces, then
// its ports.
func (e Equipement) Lignes() []Interface {
	var l []Interface
	for _, i := range e.Interfaces {
		if i.Adresse != "" {
			l = append(l, i)
		}
	}
	return append(l, e.AdressesPorts...)
}

// Principale returns the primary address: Adresse if a line holds it,
// otherwise the first address of the lines, or nothing.
func (e Equipement) Principale() string {
	l := e.Lignes()
	if e.Adresse != "" && slices.ContainsFunc(l, func(i Interface) bool { return i.Adresse == e.Adresse }) {
		return e.Adresse
	}
	if len(l) > 0 {
		return l[0].Adresse
	}
	return ""
}

// Autres returns the lines whose address is not the primary one.
func (e Equipement) Autres() []Interface {
	var l []Interface
	for _, i := range e.Lignes() {
		if i.Adresse != e.Adresse {
			l = append(l, i)
		}
	}
	return l
}

// NomSur returns the device's name as read at the given address: followed
// by the name of the interface that holds it.
func (e Equipement) NomSur(adresse string) string {
	for _, i := range e.Interfaces {
		if i.Adresse == adresse && i.Nom != "" {
			return e.Nom + " · " + i.Nom
		}
	}
	return e.Nom
}

// Adresses returns all the device's addresses, the primary one first.
func (e Equipement) Adresses() []string {
	var l []string
	if e.Adresse != "" {
		l = append(l, e.Adresse)
	}
	for _, i := range e.Autres() {
		if !slices.Contains(l, i.Adresse) {
			l = append(l, i.Adresse)
		}
	}
	return l
}

// reprendreAutresAdresses turns into interfaces the addresses entered in
// the old "Autres adresses" field (hub 1.5.0 to 1.5.2), named after the
// VLAN of their network, then empties that field.
func reprendreAutresAdresses(d *app.Deps) {
	rows, err := d.DB.Query(`SELECT id, site_id, adresse, autres_adresses FROM site_equipements WHERE autres_adresses != ''`)
	if err != nil {
		log.Printf("docsite: reprise des autres adresses : %v", err)
		return
	}
	type ligne struct {
		id, site        int64
		adresse, autres string
	}
	var l []ligne
	for rows.Next() {
		var x ligne
		if rows.Scan(&x.id, &x.site, &x.adresse, &x.autres) == nil {
			l = append(l, x)
		}
	}
	rows.Close()
	for _, x := range l {
		reseaux, err := Reseaux(context.Background(), d, x.site)
		if err != nil {
			log.Printf("docsite: reprise des autres adresses : %v", err)
			return
		}
		interfaces := []Interface{}
		for _, a := range append([]string{x.adresse}, strings.Fields(x.autres)...) {
			if a == "" {
				continue
			}
			i := Interface{Adresse: a}
			if r := ReseauDe(reseaux, a); r.VLAN != 0 {
				i.Nom = "Vlan" + strconv.Itoa(r.VLAN)
			} else {
				i.Nom = r.Nom
			}
			interfaces = append(interfaces, i)
		}
		enJSON, _ := json.Marshal(interfaces)
		if _, err := d.DB.Exec(`UPDATE site_equipements SET interfaces = ?, autres_adresses = '' WHERE id = ? AND interfaces = '[]'`, string(enJSON), x.id); err != nil {
			log.Printf("docsite: reprise des autres adresses de l'équipement %d : %v", x.id, err)
		}
	}
	if len(l) > 0 {
		log.Printf("docsite: autres adresses reprises en interfaces pour %d équipement(s)", len(l))
	}
}
