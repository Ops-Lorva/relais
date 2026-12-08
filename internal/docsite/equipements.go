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

// Supports d'un panneau de brassage autre que le cuivre.
var Supports = []string{"fibre-simplex", "fibre-duplex"}

// TypesFormulaire : les types tels que le formulaire les propose, un
// panneau fibre s'y choisit comme un type (« panneau-fibre-duplex »).
var TypesFormulaire = []string{"switch", "routeur", "pare-feu", "borne", "serveur", "enregistreur", "camera",
	"panneau", "panneau-fibre-simplex", "panneau-fibre-duplex", "onduleur", "multiprise", "autre"}

// Variantes d'un équipement de type « autre ».
var Variantes = []string{"multiprise"}

// TypesBaie : ce qui se crée depuis la vue d'une baie.
var TypesBaie = []string{"panneau", "panneau-fibre-simplex", "panneau-fibre-duplex", "multiprise", "onduleur",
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
// variante (multiprise) est du type « autre ».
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
// type, précisé du support pour un panneau fibre.
func (e Equipement) Genre() string {
	if e.Type == "panneau" && e.Support != "" {
		return "panneau-" + e.Support
	}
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
	// Interfaces : ses interfaces et leurs adresses, une par réseau où
	// il est présent.
	Interfaces    []Interface
	Support       string // panneau : "" (cuivre) ou l'un des Supports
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

// Port est un port d'un équipement, avec ce qui est branché à l'avant et,
// pour un panneau de brassage, à l'arrière.
type Port struct {
	Numero   int
	Libelle  string
	ReseauID int64
	// Connecteur et Mode : hors panneau, "" si non renseigné.
	Connecteur, Mode string
	Avant, Arriere   Lien
}

// lien rend le lien de la face.
func (p *Port) lien(face string) *Lien {
	if face == FaceArriere {
		return &p.Arriere
	}
	return &p.Avant
}

const selectionEquipements = `SELECT e.id, e.site_id, e.nom, e.type, e.marque, e.modele, e.numero_serie, e.adresse, e.mac, e.note, e.ports, e.support, e.variante, e.interfaces, e.modele_ref,
	IFNULL(i.id, 0), IFNULL(i.nom, ''), IFNULL(b.id, 0), IFNULL(b.nom, ''), IFNULL(e.position_u, 0), e.hauteur_u,
	(SELECT COUNT(DISTINCT p.numero) FROM site_ports p WHERE p.equipement_id = e.id AND p.numero <= e.ports AND (p.vers_equipement_id IS NOT NULL OR p.vers_texte != ''))
	FROM site_equipements e
	LEFT JOIN identifiants i ON i.id = e.identifiant_id AND i.retire_le IS NULL AND i.archive_le IS NULL
	LEFT JOIN site_baies b ON b.id = e.baie_id AND b.retire_le IS NULL
	WHERE e.retire_le IS NULL AND e.site_id = ?`

func scannerEquipement(rows interface{ Scan(...any) error }) (Equipement, error) {
	var e Equipement
	var interfaces string
	err := rows.Scan(&e.ID, &e.SiteID, &e.Nom, &e.Type, &e.Marque, &e.Modele, &e.NumeroSerie, &e.Adresse, &e.MAC, &e.Note, &e.Ports, &e.Support, &e.Variante, &interfaces, &e.ModeleRef,
		&e.IdentifiantID, &e.Identifiant, &e.BaieID, &e.Baie, &e.PositionU, &e.HauteurU, &e.Branches)
	if err == nil && interfaces != "" {
		_ = json.Unmarshal([]byte(interfaces), &e.Interfaces)
	}
	return e, err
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
// Réduire le nombre de ports débranche ceux qui disparaissent.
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
	e.Interfaces = interfaces
	if e.Adresse == "" {
		// Sans adresse de gestion saisie, la première interface adressée.
		for _, i := range interfaces {
			if i.Adresse != "" {
				e.Adresse = i.Adresse
				break
			}
		}
	}
	enJSON, err := json.Marshal(interfaces)
	if err != nil {
		return 0, err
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
	if e.ID == 0 {
		res, err := d.DB.ExecContext(ctx, `INSERT INTO site_equipements (site_id, nom, type, marque, modele, numero_serie, adresse, mac, ports, identifiant_id, note, cree_le, modifie_le, support, interfaces, variante)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, e.Nom, e.Type, e.Marque, e.Modele, e.NumeroSerie, e.Adresse, e.MAC, e.Ports, identifiant, e.Note, maintenant, maintenant, e.Support, string(enJSON), e.Variante)
		if err != nil {
			return 0, err
		}
		noter(ctx, d, u, "journal.site_equipment_created", e.Nom, s)
		return res.LastInsertId()
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE site_equipements SET nom = ?, type = ?, marque = ?, modele = ?, numero_serie = ?, adresse = ?, mac = ?, ports = ?, identifiant_id = ?, note = ?, modifie_le = ?, support = ?, interfaces = ?, variante = ?
		WHERE id = ? AND site_id = ? AND retire_le IS NULL`, e.Nom, e.Type, e.Marque, e.Modele, e.NumeroSerie, e.Adresse, e.MAC, e.Ports, identifiant, e.Note, maintenant, e.Support, string(enJSON), e.Variante, e.ID, s.ID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrIntrouvable
	}
	if err := debrancher(ctx, tx, e.ID, e.Ports); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	noter(ctx, d, u, "journal.site_equipment_updated", e.Nom, s)
	return e.ID, nil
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
	rows, err := d.DB.QueryContext(ctx, `SELECT p.numero, p.face, p.libelle, p.connecteur, p.mode, IFNULL(p.reseau_id, 0), IFNULL(v.id, 0), IFNULL(p.vers_port, 0), IFNULL(p.vers_face, ''), IFNULL(v.nom, ''), p.vers_texte
		FROM site_ports p
		LEFT JOIN site_equipements v ON v.id = p.vers_equipement_id AND v.retire_le IS NULL
		WHERE p.equipement_id = ? AND p.numero <= ?`, e.ID, e.Ports)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var face, libelle, connecteur, mode string
		var reseau int64
		var x Lien
		if err := rows.Scan(&n, &face, &libelle, &connecteur, &mode, &reseau, &x.ID, &x.Port, &x.Face, &x.Nom, &x.Texte); err != nil {
			return nil, err
		}
		if x.ID == 0 {
			x.Port, x.Face = 0, ""
		}
		p := &l[n-1]
		*p.lien(face) = x
		if face == FaceAvant {
			p.Libelle, p.ReseauID, p.Connecteur, p.Mode = libelle, reseau, connecteur, mode
		}
	}
	return l, rows.Err()
}

// ecrirePorts enregistre les ports de l'équipement e. Un lien vers la
// face d'un port d'un autre équipement du site est tenu des deux côtés :
// l'autre face pointe en retour, et ce que l'une ou l'autre tenait avant
// est débranché.
func ecrirePorts(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement, ports []Port) error {
	autres, err := Equipements(ctx, d, s.ID)
	if err != nil {
		return err
	}
	reseaux, err := Reseaux(ctx, d, s.ID)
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
	const poser = `INSERT INTO site_ports (equipement_id, numero, face, libelle, reseau_id, vers_texte, connecteur, mode) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET libelle = excluded.libelle, reseau_id = excluded.reseau_id, vers_texte = excluded.vers_texte,
		connecteur = excluded.connecteur, mode = excluded.mode`
	const relier = `INSERT INTO site_ports (equipement_id, numero, face, vers_equipement_id, vers_port, vers_face) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET vers_equipement_id = excluded.vers_equipement_id,
		vers_port = excluded.vers_port, vers_face = excluded.vers_face, vers_texte = ''`
	for _, p := range ports {
		if p.Numero < 1 || p.Numero > e.Ports {
			continue
		}
		if (p.Connecteur != "" && !slices.Contains(Connecteurs, p.Connecteur)) || (p.Mode != "" && !slices.Contains(Modes, p.Mode)) {
			return ErrSaisie{"sitedoc.error.port"}
		}
		var reseau any
		if p.ReseauID != 0 {
			if !slices.ContainsFunc(reseaux, func(r Reseau) bool { return r.ID == p.ReseauID }) {
				return ErrSaisie{"sitedoc.error.network"}
			}
			reseau = p.ReseauID
		}
		for _, face := range Faces(e.Type) {
			x := *p.lien(face)
			x.Texte = strings.TrimSpace(x.Texte)
			if x.ID != 0 {
				k := slices.IndexFunc(autres, func(a Equipement) bool { return a.ID == x.ID })
				if k < 0 || x.Port < 1 || x.Port > autres[k].Ports || !slices.Contains(Faces(autres[k].Type), x.Face) ||
					(x.ID == e.ID && x.Port == p.Numero && x.Face == face) {
					return ErrSaisie{"sitedoc.error.link"}
				}
				x.Texte = ""
			}
			if err := libere(e.ID, p.Numero, face); err != nil {
				return err
			}
			libelle, res, connecteur, mode := "", any(nil), "", ""
			if face == FaceAvant {
				libelle, res = strings.TrimSpace(p.Libelle), reseau
				if e.Type != "panneau" {
					connecteur, mode = p.Connecteur, p.Mode
				}
			}
			if _, err := tx.ExecContext(ctx, poser, e.ID, p.Numero, face, libelle, res, x.Texte, connecteur, mode); err != nil {
				return err
			}
			if x.ID == 0 {
				continue
			}
			if err := libere(x.ID, x.Port, x.Face); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, relier, e.ID, p.Numero, face, x.ID, x.Port, x.Face); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, relier, x.ID, x.Port, x.Face, e.ID, p.Numero, face); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE site_equipements SET modifie_le = ? WHERE id = ?`, time.Now().Unix(), e.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_equipment_ports", e.Nom, s)
	return nil
}

// Interface est une interface d'un équipement : un port routé, une
// interface de VLAN, une patte de routeur.
type Interface struct {
	Nom     string `json:"nom"`
	Adresse string `json:"adresse"`
}

// interfacesMax borne les interfaces d'une fiche.
const interfacesMax = 64

// validerInterfaces nettoie les interfaces saisies : lignes vides et
// doublons écartés, adresses mises en forme.
func validerInterfaces(saisie []Interface) ([]Interface, error) {
	l := []Interface{}
	for _, i := range saisie {
		i.Nom, i.Adresse = strings.TrimSpace(i.Nom), strings.TrimSpace(i.Adresse)
		if i.Nom == "" && i.Adresse == "" {
			continue
		}
		if len(i.Nom) > 60 {
			return nil, ErrSaisie{"sitedoc.error.interface"}
		}
		if i.Adresse != "" {
			a, err := netip.ParseAddr(i.Adresse)
			if err != nil {
				return nil, ErrSaisie{"sitedoc.error.address"}
			}
			i.Adresse = a.String()
		}
		if !slices.Contains(l, i) {
			l = append(l, i)
		}
	}
	if len(l) > interfacesMax {
		return nil, ErrSaisie{"sitedoc.error.interface"}
	}
	return l, nil
}

// Autres rend les interfaces dont l'adresse n'est pas celle de gestion.
func (e Equipement) Autres() []Interface {
	var l []Interface
	for _, i := range e.Interfaces {
		if i.Adresse != "" && i.Adresse != e.Adresse {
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

// Adresses rend toutes les adresses de l'équipement, celle de gestion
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
