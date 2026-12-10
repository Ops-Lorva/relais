package docsite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Slot is a slot of a modular patch panel: a short name ("A"), and the
// cassette it holds, if any: its number of ports (0: empty slot), their
// medium, and where its cable goes. ID identifies the slot within its
// panel, so that a renamed or moved slot keeps its ports.
type Slot struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Ports       int    `json:"ports,omitempty"`
	Medium      string `json:"medium,omitempty"`
	Destination string `json:"destination,omitempty"`
}

// Bounds of a panel's slots.
const (
	slotsMax           = 48
	slotNameMax        = 16
	slotDestinationMax = 80
)

// readSlots reads the slots column.
func readSlots(s string) []Slot {
	var l []Slot
	if s != "" {
		_ = json.Unmarshal([]byte(s), &l)
	}
	return l
}

// Modular says that the device is a patch panel made of slots: its ports
// are those of its cassettes, in slot order.
func (e Equipement) Modular() bool { return e.Type == "panneau" && len(e.Slots) > 0 }

// slotOf returns the slot of port n of a modular panel and the port's
// rank in its cassette (from 1); false outside the cassettes.
func (e Equipement) slotOf(n int) (Slot, int, bool) {
	if !e.Modular() {
		return Slot{}, 0, false
	}
	for _, x := range e.Slots {
		if n >= 1 && n <= x.Ports {
			return x, n, true
		}
		n -= x.Ports
	}
	return Slot{}, 0, false
}

// PortName returns the name of port n as it is read on site: "<slot>-<n>"
// on a modular panel, padded to the size of the cassette ("A-1" on 6
// ports, "D-07" on 12), its number otherwise.
func (e Equipement) PortName(n int) string {
	if x, k, ok := e.slotOf(n); ok {
		return fmt.Sprintf("%s-%0*d", x.Name, len(strconv.Itoa(x.Ports)), k)
	}
	return strconv.Itoa(n)
}

// PortNumber returns the number of the port named name (as PortName
// writes it, case and padding aside), 0 if the device has no such port. A
// modular panel's ports are only named by their slot.
func (e Equipement) PortNumber(name string) int {
	name = strings.TrimSpace(name)
	if !e.Modular() {
		n, err := strconv.Atoi(name)
		if err != nil || n < 1 || n > e.Ports {
			return 0
		}
		return n
	}
	i := strings.LastIndex(name, "-")
	if i < 0 {
		return 0
	}
	k, err := strconv.Atoi(name[i+1:])
	if err != nil {
		return 0
	}
	debut := 0
	for _, x := range e.Slots {
		if strings.EqualFold(x.Name, strings.TrimSpace(name[:i])) {
			if k < 1 || k > x.Ports {
				return 0
			}
			return debut + k
		}
		debut += x.Ports
	}
	return 0
}

// SlotStarts returns, for each slot, the number of its cassette's first
// port.
func (e Equipement) SlotStarts() []int {
	l := make([]int, len(e.Slots))
	n := 1
	for k, x := range e.Slots {
		l[k] = n
		n += x.Ports
	}
	return l
}

// validSlots cleans up the slots entered and gives the new ones an id;
// returns them and their total of ports.
func validSlots(old, entered []Slot) ([]Slot, int, error) {
	if len(entered) > slotsMax {
		return nil, 0, ErrSaisie{"sitedoc.error.slot_count"}
	}
	next := 1
	for _, x := range old {
		next = max(next, x.ID+1)
	}
	l := []Slot{}
	total := 0
	for _, x := range entered {
		x.Name, x.Destination = strings.TrimSpace(x.Name), strings.TrimSpace(x.Destination)
		if x.Name == "" || len([]rune(x.Name)) > slotNameMax || slices.ContainsFunc(l, func(y Slot) bool { return strings.EqualFold(y.Name, x.Name) }) {
			return nil, 0, ErrSaisie{"sitedoc.error.slot_name"}
		}
		if len([]rune(x.Destination)) > slotDestinationMax {
			return nil, 0, ErrSaisie{"sitedoc.error.slot_destination"}
		}
		if x.Medium != "" && !slices.Contains(Supports, x.Medium) {
			return nil, 0, ErrSaisie{"sitedoc.error.port"}
		}
		if x.Ports < 0 || x.Ports > PortsMax {
			return nil, 0, ErrSaisie{"sitedoc.error.slot_ports"}
		}
		switch {
		case x.Ports == 0:
			x.Medium = ""
		case x.Medium == "":
			x.Medium = Supports[0]
		}
		if total += x.Ports; total > PortsMax {
			return nil, 0, ErrSaisie{"sitedoc.error.slot_ports"}
		}
		if x.ID <= 0 || !slices.ContainsFunc(old, func(y Slot) bool { return y.ID == x.ID }) || slices.ContainsFunc(l, func(y Slot) bool { return y.ID == x.ID }) {
			x.ID = next
			next++
		}
		l = append(l, x)
	}
	return l, total, nil
}

// SaveSlots saves the slots of patch panel e of the site, as the sheet's
// slots list does.
func SaveSlots(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, e Equipement, slots []Slot) error {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return err
	}
	return writeSlots(ctx, d, u, s, e, slots)
}

// writeSlots replaces the slots of patch panel e, in order. The panel's
// ports become those of the cassettes: a slot keeps the ports of its
// cassette (by its id, whatever its name and place), up to its new size;
// the ports that disappear are cleared and unplugged on both ends. A
// flat panel that receives its first cassettes keeps its ports by
// number. Without slots the panel is flat again, without ports.
func writeSlots(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement, entered []Slot) error {
	// The slots as saved: the caller's may be those it edits.
	e, err := lireEquipement(ctx, d, s.ID, e.ID)
	if err != nil {
		return err
	}
	if e.Type != "panneau" {
		return ErrSaisie{"sitedoc.error.type"}
	}
	var old []Slot
	if e.Modular() {
		old = e.Slots
	}
	slots, total, err := validSlots(old, entered)
	if err != nil {
		return err
	}
	// Previous number → new number of each kept port.
	kept := map[int]int{}
	if e.Modular() {
		starts := e.SlotStarts()
		n := 1
		for _, x := range slots {
			if k := slices.IndexFunc(old, func(y Slot) bool { return y.ID == x.ID }); k >= 0 {
				for i := range min(old[k].Ports, x.Ports) {
					kept[starts[k]+i] = n + i
				}
			}
			n += x.Ports
		}
	} else {
		for n := 1; n <= min(e.Ports, total); n++ {
			kept[n] = n
		}
	}
	column := ""
	if len(slots) > 0 {
		b, err := json.Marshal(slots)
		if err != nil {
			return err
		}
		column = string(b)
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := renumberPorts(ctx, tx, e.ID, kept); err != nil {
		return err
	}
	n := 1
	for _, x := range slots {
		if x.Ports > 0 {
			if err := poserSupports(ctx, tx, e.ID, n, n+x.Ports-1, x.Medium); err != nil {
				return err
			}
		}
		n += x.Ports
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET slots = ?, ports = ?, modifie_le = ? WHERE id = ?`, column, total, time.Now().Unix(), e.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_equipment_slots", e.Nom, s)
	return nil
}

// portRow is what a side of a port holds.
type portRow struct {
	libelle, tagues, connecteur, mode, adresse, support, versTexte string
	reseau, versEquipement, versPort                               sql.NullInt64
	versFace                                                       sql.NullString
}

// renumberPorts gives the ports of device id their new numbers: kept maps
// the previous number of each kept port to its new one. The content of
// each side is rewritten in place (the rows keep their keys), the links
// that point to the device follow, and every other port is cleared and
// unplugged on both ends.
func renumberPorts(ctx context.Context, tx *sql.Tx, id int64, kept map[int]int) error {
	type side struct {
		numero int
		face   string
	}
	rows, err := tx.QueryContext(ctx, `SELECT numero, face, libelle, reseau_id, reseaux_tagues, connecteur, mode, adresse, support, vers_equipement_id, vers_port, vers_face, vers_texte
		FROM site_ports WHERE equipement_id = ?`, id)
	if err != nil {
		return err
	}
	before := map[side]portRow{}
	for rows.Next() {
		var k side
		var p portRow
		if err := rows.Scan(&k.numero, &k.face, &p.libelle, &p.reseau, &p.tagues, &p.connecteur, &p.mode, &p.adresse, &p.support, &p.versEquipement, &p.versPort, &p.versFace, &p.versTexte); err != nil {
			rows.Close()
			return err
		}
		before[k] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// The other devices' sides that point to this one.
	type far struct {
		equipement int64
		side
		port int
	}
	rows, err = tx.QueryContext(ctx, `SELECT equipement_id, numero, face, vers_port FROM site_ports WHERE vers_equipement_id = ? AND equipement_id != ? AND vers_port IS NOT NULL`, id, id)
	if err != nil {
		return err
	}
	var others []far
	for rows.Next() {
		var x far
		if err := rows.Scan(&x.equipement, &x.numero, &x.face, &x.port); err != nil {
			rows.Close()
			return err
		}
		others = append(others, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, x := range others {
		if n, ok := kept[x.port]; ok {
			_, err = tx.ExecContext(ctx, `UPDATE site_ports SET vers_port = ? WHERE equipement_id = ? AND numero = ? AND face = ?`, n, x.equipement, x.numero, x.face)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL WHERE equipement_id = ? AND numero = ? AND face = ?`, x.equipement, x.numero, x.face)
		}
		if err != nil {
			return err
		}
	}
	// The new content of each side: that of its previous number, a link to
	// the device itself following its end; nothing for the others.
	after := map[side]portRow{}
	for k := range before {
		after[k] = portRow{}
	}
	for k, p := range before {
		n, ok := kept[k.numero]
		if !ok {
			continue
		}
		if p.versEquipement.Valid && p.versEquipement.Int64 == id {
			if m, ok := kept[int(p.versPort.Int64)]; ok {
				p.versPort.Int64 = int64(m)
			} else {
				p.versEquipement, p.versPort, p.versFace = sql.NullInt64{}, sql.NullInt64{}, sql.NullString{}
			}
		}
		after[side{n, k.face}] = p
	}
	const write = `INSERT INTO site_ports (equipement_id, numero, face, libelle, reseau_id, reseaux_tagues, connecteur, mode, adresse, support, vers_equipement_id, vers_port, vers_face, vers_texte)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET libelle = excluded.libelle, reseau_id = excluded.reseau_id, reseaux_tagues = excluded.reseaux_tagues,
		connecteur = excluded.connecteur, mode = excluded.mode, adresse = excluded.adresse, support = excluded.support, vers_equipement_id = excluded.vers_equipement_id,
		vers_port = excluded.vers_port, vers_face = excluded.vers_face, vers_texte = excluded.vers_texte`
	for k, p := range after {
		if _, err := tx.ExecContext(ctx, write, id, k.numero, k.face, p.libelle, p.reseau, p.tagues, p.connecteur, p.mode, p.adresse, p.support,
			p.versEquipement, p.versPort, p.versFace, p.versTexte); err != nil {
			return err
		}
	}
	return nil
}

// nextSlotName returns the name that follows name in a series of slots:
// the next letter ("A", "B"…), or the next number at its end ("S1",
// "S2"…); empty when there is none. The first of a series is "A".
func nextSlotName(name string) string {
	if name == "" {
		return "A"
	}
	r := []rune(name)
	if c := r[len(r)-1]; (c >= 'A' && c < 'Z') || (c >= 'a' && c < 'z') {
		return string(r[:len(r)-1]) + string(c+1)
	}
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	if i == len(name) {
		return ""
	}
	n, err := strconv.Atoi(name[i:])
	if err != nil {
		return ""
	}
	return name[:i] + fmt.Sprintf("%0*d", len(name)-i, n+1)
}

// countOf reads a number of ports from a form: empty means 0, anything
// that is not a number -1 (refused).
func countOf(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// slotsEnregistrer receives the slots list of a panel's sheet (slots:
// their number; sid_K, sn_K, sp_K, sm_K, sd_K, sx_K: removed). The add
// button then adds a series of slots (ajout_sc slots from name ajout_sn,
// with ajout_sp ports of medium ajout_sm each).
func slotsEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	e, err := lireEquipement(ctx, d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		introuvable(w, r)
		return
	}
	var l []Slot
	for k := range min(entier(r.PostFormValue("slots")), slotsMax) {
		n := strconv.Itoa(k)
		if r.PostFormValue("sx_"+n) != "" {
			continue
		}
		id, _ := strconv.Atoi(r.PostFormValue("sid_" + n))
		l = append(l, Slot{ID: id, Name: r.PostFormValue("sn_" + n), Ports: countOf(r.PostFormValue("sp_" + n)),
			Medium: r.PostFormValue("sm_" + n), Destination: r.PostFormValue("sd_" + n)})
	}
	if r.PostFormValue("ajout") == "slots" {
		n := entier(r.PostFormValue("ajout_sc"))
		if n < 1 || n > slotsMax {
			afficherEquipement(w, r, d, s, e, ErrSaisie{"sitedoc.error.slot_count"})
			return
		}
		name := strings.TrimSpace(r.PostFormValue("ajout_sn"))
		for range n {
			l = append(l, Slot{Name: name, Ports: countOf(r.PostFormValue("ajout_sp")), Medium: r.PostFormValue("ajout_sm")})
			name = nextSlotName(name)
		}
	}
	err = writeSlots(ctx, d, app.UtilisateurDe(ctx), s, e, l)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherEquipement(w, r, d, s, e, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.CheminEquipements()+"/"+strconv.FormatInt(e.ID, 10)+"#slots", http.StatusSeeOther)
	}
}
