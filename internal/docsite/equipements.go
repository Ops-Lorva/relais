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

// Types liste les types d'équipement, dans l'ordre du formulaire.
var Types = []string{"switch", "routeur", "pare-feu", "borne", "serveur", "enregistreur", "camera", "panneau", "onduleur", "autre"}

// Supports d'un port de panneau de brassage : cuivre, fibre simplex (un
// brin) ou duplex (une paire).
var Supports = []string{"rj45", "fibre-simplex", "fibre-duplex"}

// TypesFormulaire : les types tels que le formulaire les propose.
var TypesFormulaire = []string{"switch", "routeur", "pare-feu", "borne", "serveur", "enregistreur", "camera",
	"panneau", "onduleur", "multiprise", "autre"}

// Variantes d'un équipement de type « autre ».
var Variantes = []string{"multiprise"}

// TypesBaie : ce qui se crée depuis la vue d'une baie.
var TypesBaie = []string{"panneau", "multiprise", "onduleur",
	"switch", "routeur", "pare-feu", "serveur", "enregistreur", "autre"}

// TypesAModele : les types qui se choisissent dans le catalogue de
// modèles.
var TypesAModele = []string{"switch", "routeur", "pare-feu", "onduleur"}

// Rackable dit si l'équipement se propose au placement dans une baie :
// ni caméra ni borne Wi‑Fi.
func (e Equipement) Rackable() bool { return e.Type != "camera" && e.Type != "borne" }

// Connecteurs et Modes d'un port, hors panneau.
var (
	Connecteurs = []string{"rj45", "sfp"}
	Modes       = []string{"acces", "trunk"}
)

// VarianteDuChoix rend la variante que porte le choix du formulaire.
func VarianteDuChoix(choix string) string {
	if slices.Contains(Variantes, choix) {
		return choix
	}
	return ""
}

// TypeEtSupport sépare le choix du formulaire en type et support ; une
// variante (multiprise) est du type « autre ». Un panneau fibre choisi
// comme un type (« panneau-fibre-duplex », avant la 970) est un panneau
// dont les ports créés avec la fiche ont ce support.
func TypeEtSupport(choix string) (string, string) {
	if slices.Contains(Variantes, choix) {
		return "autre", ""
	}
	if s, ok := strings.CutPrefix(choix, "panneau-"); ok && slices.Contains(Supports, s) {
		return "panneau", s
	}
	return choix, ""
}

// Genre rend le choix du formulaire qui correspond à l'équipement : son
// type, ou sa variante.
func (e Equipement) Genre() string {
	if e.Type == "autre" && e.Variante != "" {
		return e.Variante
	}
	return e.Type
}

// PortsMax est le plus grand nombre de ports d'un équipement.
const PortsMax = 128

// Equipement est un équipement documenté d'un site. IdentifiantID nul :
// non rattaché. Identifiant, Branches : en lecture (nom de
// l'identifiant, ports documentés comme branchés).
type Equipement struct {
	ID, SiteID                             int64
	Nom, Type, Marque, Modele, NumeroSerie string
	// Interfaces : ses interfaces logiques (vlan10, LAN…) et leurs
	// adresses ; AdressesPorts : les adresses portées par ses ports
	// (Port : le numéro), en lecture. Adresse est l'adresse principale,
	// celle d'une de ces lignes.
	Interfaces    []Interface
	AdressesPorts []Interface
	// Support : panneau, support des ports créés avec la fiche ("" :
	// RJ45).
	Support       string
	Variante      string // autre : "" ou l'une des Variantes
	Adresse, Note string
	MAC           string
	Ports         int
	IdentifiantID int64
	Identifiant   string
	Branches      int
	// BaieID nul : hors baie. Baie : son nom, en lecture. PositionU : unité
	// du bas ; HauteurU : unités occupées.
	BaieID              int64
	Baie                string
	PositionU, HauteurU int
	// ModeleRef : le modèle du catalogue choisi pour lui, vide sans.
	ModeleRef string
}

// HautU rend l'unité la plus haute qu'occupe l'équipement dans sa baie.
func (e Equipement) HautU() int { return e.PositionU + e.HauteurU - 1 }

// Faces d'un port. Un panneau de brassage a les deux, tout autre
// équipement la seule face avant.
const (
	FaceAvant   = "avant"
	FaceArriere = "arriere"
)

// Faces rend les faces des ports d'un équipement de ce type.
func Faces(typ string) []string {
	if typ == "panneau" {
		return []string{FaceAvant, FaceArriere}
	}
	return []string{FaceAvant}
}

// Lien dit ce qui est branché sur une face d'un port : la face d'un port
// d'un autre équipement du site (ID, Port, Face ; Nom en lecture), ou un
// texte libre.
type Lien struct {
	ID    int64
	Port  int
	Face  string
	Nom   string
	Texte string
}

// Vide dit que rien n'est branché.
func (l Lien) Vide() bool { return l.ID == 0 && l.Texte == "" }

// Tague dit que le réseau id est tagué sur le port.
func (p Port) Tague(id int64) bool { return slices.Contains(p.Tagues, id) }

// lireTagues lit la colonne reseaux_tagues.
func lireTagues(s string) []int64 {
	var l []int64
	for _, x := range strings.Split(s, ",") {
		if id, err := strconv.ParseInt(x, 10, 64); err == nil && id > 0 && !slices.Contains(l, id) {
			l = append(l, id)
		}
	}
	return l
}

// ecrireTagues rend la colonne reseaux_tagues.
func ecrireTagues(l []int64) string {
	t := make([]string, len(l))
	for k, id := range l {
		t[k] = strconv.FormatInt(id, 10)
	}
	return strings.Join(t, ",")
}

// Port est un port d'un équipement, avec ce qui est branché à l'avant et,
// pour un panneau de brassage, à l'arrière.
type Port struct {
	Numero   int
	Libelle  string
	ReseauID int64
	// Tagues : les réseaux tagués du port, en plus de ReseauID (natif).
	Tagues []int64
	// Connecteur et Mode : hors panneau, "" si non renseigné ; Support :
	// panneau, "" ou l'un des Supports.
	Connecteur, Mode, Support string
	// Adresse : celle que porte le port, hors panneau.
	Adresse        string
	Avant, Arriere Lien
}

// lien rend le lien de la face.
func (p *Port) lien(face string) *Lien {
	if face == FaceArriere {
		return &p.Arriere
	}
	return &p.Avant
}

const selectionEquipements = `SELECT e.id, e.site_id, e.nom, e.type, e.marque, e.modele, e.numero_serie, e.adresse, e.mac, e.note, e.ports, e.variante, e.interfaces, e.modele_ref,
	IFNULL((SELECT group_concat(p.numero || ' ' || p.adresse, ' ') FROM site_ports p WHERE p.equipement_id = e.id AND p.face = 'avant' AND p.adresse != '' AND p.numero <= e.ports), ''),
	IFNULL(i.id, 0), IFNULL(i.nom, ''), IFNULL(b.id, 0), IFNULL(b.nom, ''), IFNULL(e.position_u, 0), e.hauteur_u,
	(SELECT COUNT(DISTINCT p.numero) FROM site_ports p WHERE p.equipement_id = e.id AND p.numero <= e.ports AND (p.vers_equipement_id IS NOT NULL OR p.vers_texte != ''))
	FROM site_equipements e
	LEFT JOIN identifiants i ON i.id = e.identifiant_id AND i.retire_le IS NULL AND i.archive_le IS NULL
	LEFT JOIN site_baies b ON b.id = e.baie_id AND b.retire_le IS NULL
	WHERE e.retire_le IS NULL AND e.site_id = ?`

func scannerEquipement(rows interface{ Scan(...any) error }) (Equipement, error) {
	var e Equipement
	var interfaces, adressesPorts string
	err := rows.Scan(&e.ID, &e.SiteID, &e.Nom, &e.Type, &e.Marque, &e.Modele, &e.NumeroSerie, &e.Adresse, &e.MAC, &e.Note, &e.Ports, &e.Variante, &interfaces, &e.ModeleRef,
		&adressesPorts, &e.IdentifiantID, &e.Identifiant, &e.BaieID, &e.Baie, &e.PositionU, &e.HauteurU, &e.Branches)
	if err == nil {
		e.Interfaces, e.AdressesPorts = lireLignes(interfaces, adressesPorts)
	}
	return e, err
}

// lireLignes lit les interfaces (JSON) et les adresses des ports
// (« numéro adresse » séparés par une espace), rangées par numéro.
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

// Equipements rend les équipements du site, par nom.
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
		l = append(l, e)
	}
	return l, rows.Err()
}

// appliquerModele pose sur l'équipement id le modèle x du catalogue : sa
// référence, le connecteur de chacun de ses ports et, tant qu'il n'est pas
// dans une baie, sa hauteur. ref vide : l'équipement n'a plus de modèle.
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

// dernierPortDocumente rend le plus grand numéro de port de l'équipement
// qui porte une information (libellé, réseau, lien, adresse), 0 sans.
func dernierPortDocumente(ctx context.Context, d *app.Deps, id int64) (int, error) {
	if id == 0 {
		return 0, nil
	}
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(numero), 0) FROM site_ports WHERE equipement_id = ?
		AND (libelle <> '' OR reseau_id IS NOT NULL OR reseaux_tagues <> '' OR vers_equipement_id IS NOT NULL OR vers_texte <> '' OR adresse <> '')`, id).Scan(&n)
	return n, err
}

// LireEquipement rend l'équipement id du site ; ErrIntrouvable s'il est
// retiré ou d'un autre site. Le site doit avoir été contrôlé par
// l'appelant.
func LireEquipement(ctx context.Context, d *app.Deps, siteID, id int64) (Equipement, error) {
	return lireEquipement(ctx, d, siteID, id)
}

func lireEquipement(ctx context.Context, d *app.Deps, siteID, id int64) (Equipement, error) {
	e, err := scannerEquipement(d.DB.QueryRowContext(ctx, selectionEquipements+` AND e.id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrIntrouvable
	}
	return e, err
}

// Charge compte, pour chaque réseau, les équipements dont l'adresse est
// dans son sous-réseau.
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

// ReseauDe rend le réseau du site qui contient l'adresse (le plus précis),
// ou un réseau vide.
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

// completerMarques donne leur marque, d'après le registre des préfixes
// MAC, aux équipements qui ont une adresse MAC et pas de marque.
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

// ecrireEquipement crée (ID nul) ou modifie l'équipement e ; rend son id.
// À la création, l'adresse saisie devient une ligne de la liste « Ports et
// interfaces », la principale : le port d'un équipement à un seul port
// (caméra, borne), sinon une interface sans nom. La modification laisse
// adresses et interfaces, qui s'écrivent avec les ports (ecrirePorts) ;
// réduire le nombre de ports débranche ceux qui disparaissent.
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
		res, err := tx.ExecContext(ctx, `UPDATE site_equipements SET nom = ?, type = ?, marque = ?, modele = ?, numero_serie = ?, mac = ?, ports = ?, identifiant_id = ?, note = ?, modifie_le = ?, variante = ?
			WHERE id = ? AND site_id = ? AND retire_le IS NULL`, e.Nom, e.Type, e.Marque, e.Modele, e.NumeroSerie, e.MAC, e.Ports, identifiant, e.Note, maintenant, e.Variante, e.ID, s.ID)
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
		// Sans adresse saisie, la première interface adressée.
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

// poserSupports donne le support (vide : RJ45) aux ports de..a du panneau
// id.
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

// recalerAdresse garde l'adresse principale de l'équipement id parmi ses
// lignes : si elle n'y est plus, elle devient la première adresse de ses
// interfaces, puis de ses ports, ou rien.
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

// debrancher défait, des deux côtés, les liens des ports de l'équipement
// id au-delà du port gardes (0 : tous).
func debrancher(ctx context.Context, tx *sql.Tx, id int64, gardes int) error {
	if _, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL
		WHERE vers_equipement_id = ? AND vers_port > ?`, id, gardes); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE site_ports SET vers_equipement_id = NULL, vers_port = NULL, vers_face = NULL, vers_texte = ''
		WHERE equipement_id = ? AND numero > ?`, id, gardes)
	return err
}

// retirerEquipement retire l'équipement (retire_le) et le débranche.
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

// PortsDe rend les e.Ports ports de l'équipement, dans l'ordre, les
// non documentés compris.
func PortsDe(ctx context.Context, d *app.Deps, e Equipement) ([]Port, error) {
	l := make([]Port, e.Ports)
	for k := range l {
		l[k].Numero = k + 1
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT p.numero, p.face, p.libelle, p.connecteur, p.mode, p.support, p.adresse, IFNULL(p.reseau_id, 0), p.reseaux_tagues, IFNULL(v.id, 0), IFNULL(p.vers_port, 0), IFNULL(p.vers_face, ''), IFNULL(v.nom, ''), p.vers_texte
		FROM site_ports p
		LEFT JOIN site_equipements v ON v.id = p.vers_equipement_id AND v.retire_le IS NULL
		WHERE p.equipement_id = ? AND p.numero <= ?`, e.ID, e.Ports)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var face, libelle, connecteur, mode, support, adresse, tagues string
		var reseau int64
		var x Lien
		if err := rows.Scan(&n, &face, &libelle, &connecteur, &mode, &support, &adresse, &reseau, &tagues, &x.ID, &x.Port, &x.Face, &x.Nom, &x.Texte); err != nil {
			return nil, err
		}
		if x.ID == 0 {
			x.Port, x.Face = 0, ""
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

// SaisiePorts est la liste « Ports et interfaces » d'un équipement telle
// qu'enregistrée : ses interfaces logiques ; ses ports gardés, dans
// l'ordre, renumérotés à la suite (Numero : leur numéro d'avant, 0 pour un
// port ajouté ; un lien vers un port de l'équipement lui-même suit ce
// numéro d'avant) ; l'adresse de la ligne marquée principale.
type SaisiePorts struct {
	Interfaces []Interface
	Ports      []Port
	Principale string
}

// ecrirePorts enregistre la liste « Ports et interfaces » de l'équipement
// e : ses interfaces, ses ports et leur nombre, son adresse principale. Un
// lien vers la face d'un port d'un autre équipement du site est tenu des
// deux côtés : l'autre face pointe en retour, et ce que l'une ou l'autre
// tenait avant est débranché. Les ports retirés le sont en fin de liste :
// ceux qui les suivaient prennent leur numéro, avec leurs liens.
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
	vues := map[string]bool{}
	for _, i := range interfaces {
		if i.Adresse != "" {
			vues[i.Adresse] = true
		}
	}
	// Numéro d'avant → nouveau numéro, pour les liens de l'équipement
	// vers lui-même.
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
		// Tagués : des réseaux du site, sans le natif ni doublon ; aucun
		// sur un panneau.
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
	// libere défait le lien que tient la face (eq, n, face), chez elle et
	// en face.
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
	// Au-delà du dernier port gardé : plus rien de branché ni de saisi.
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

// Interface est une interface logique d'un équipement (interface de VLAN,
// patte de routeur) ou, en lecture, l'adresse d'un de ses ports (Port :
// son numéro).
type Interface struct {
	Nom     string `json:"nom"`
	Libelle string `json:"libelle,omitempty"`
	Adresse string `json:"adresse"`
	Port    int    `json:"-"`
}

// interfacesMax borne les interfaces d'une fiche.
const interfacesMax = 64

// validerInterfaces nettoie les interfaces saisies : lignes sans nom ni
// adresse et doublons écartés, adresses mises en forme ; une adresse ne
// sert qu'une fois.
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

// Lignes rend les lignes adressées de l'équipement : ses interfaces, puis
// ses ports.
func (e Equipement) Lignes() []Interface {
	var l []Interface
	for _, i := range e.Interfaces {
		if i.Adresse != "" {
			l = append(l, i)
		}
	}
	return append(l, e.AdressesPorts...)
}

// Principale rend l'adresse principale : Adresse si une ligne la porte,
// sinon la première adresse des lignes, ou rien.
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

// Autres rend les lignes dont l'adresse n'est pas la principale.
func (e Equipement) Autres() []Interface {
	var l []Interface
	for _, i := range e.Lignes() {
		if i.Adresse != e.Adresse {
			l = append(l, i)
		}
	}
	return l
}

// NomSur rend le nom de l'équipement tel qu'il se lit à l'adresse
// donnée : suivi du nom de l'interface qui la porte.
func (e Equipement) NomSur(adresse string) string {
	for _, i := range e.Interfaces {
		if i.Adresse == adresse && i.Nom != "" {
			return e.Nom + " · " + i.Nom
		}
	}
	return e.Nom
}

// Adresses rend toutes les adresses de l'équipement, la principale
// d'abord.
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

// reprendreAutresAdresses range en interfaces les adresses saisies dans
// l'ancien champ « Autres adresses » (hub 1.5.0 à 1.5.2), nommées d'après
// le VLAN de leur réseau, puis vide ce champ.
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
