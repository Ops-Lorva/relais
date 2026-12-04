package equipements

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// libelle joint les parties non vides par « · ».
func libelle(parties ...string) string {
	var l []string
	for _, p := range parties {
		if p = strings.TrimSpace(p); p != "" {
			l = append(l, p)
		}
	}
	return strings.Join(l, " · ")
}

// Connexions rend les connexions proposées dans les formulaires du
// boîtier, dans cet ordre : ses ports console (« console:<port> »), puis
// les équipements de son site (ou de lui) joignables en SSH ou telnet
// (« ssh:<adresse> »), puis les candidats « à identifier » non rattachés :
// hôtes du scan (selon leurs ports 22 et 23), voisins CDP/LLDP, ajouts
// manuels. Rien si u ne voit pas le boîtier. Les connexions déclarées
// (coffre) ne se lisent pas ici : voir executions.ConnexionDeclaree.
func Connexions(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) ([]formulaire.Option, error) {
	var siteID sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&siteID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var site *int64
	if siteID.Valid {
		site = &siteID.Int64
	}
	if !auth.PeutVoirSite(u, site) {
		return nil, nil
	}
	if err := synchroniser(ctx, d, boitierID); err != nil {
		log.Printf("equipements: candidats du boîtier %d : %v", boitierID, err)
	}
	var l []formulaire.Option
	ajouter := func(valeur, lib, groupe string) {
		if !slices.ContainsFunc(l, func(o formulaire.Option) bool { return o.Valeur == valeur }) {
			l = append(l, formulaire.Option{Valeur: valeur, Libelle: lib, Groupe: groupe})
		}
	}

	groupe := i18n.TC(ctx, "equipements.group.ports")
	if err := parcourir(ctx, d, `SELECT p.port_id, IFNULL(p.nom, ''), IFNULL((SELECT e.nom FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.type = 'console' AND c.boitier_id = p.boitier_id AND c.port_id = p.port_id ORDER BY c.vu_le DESC LIMIT 1), '')
		FROM ports_console p WHERE p.boitier_id = ? ORDER BY p.port_id`, []any{boitierID}, func(rows *sql.Rows) error {
		var port, nom, equipement string
		if err := rows.Scan(&port, &nom, &equipement); err != nil {
			return err
		}
		if nom == port {
			nom = ""
		}
		ajouter("console:"+port, libelle(port, nom, equipement), groupe)
		return nil
	}); err != nil {
		return nil, err
	}

	groupe = i18n.TC(ctx, "equipements.group.equipment")
	if err := parcourir(ctx, d, `SELECT c.type, c.adresse, IFNULL(e.nom, ''), IFNULL(e.modele, '') FROM equipement_connexions c
		JOIN equipements e ON e.id = c.equipement_id
		WHERE c.type IN ('ssh', 'telnet') AND c.adresse IS NOT NULL AND e.candidat = 0
			AND (c.boitier_id = ? OR e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
		UNION ALL SELECT 'ssh', adresse_gestion, IFNULL(nom, ''), IFNULL(modele, '') FROM equipements
		WHERE IFNULL(adresse_gestion, '') != '' AND candidat = 0 AND (boitier_id = ? OR (site_id IS NOT NULL AND site_id = ?))
		ORDER BY 3, 2, 1 DESC`, []any{boitierID, boitierID, siteID, boitierID, siteID}, func(rows *sql.Rows) error {
		var typ, brute, nom, modele string
		if err := rows.Scan(&typ, &brute, &nom, &modele); err != nil {
			return err
		}
		if a, ok := adresse(brute); ok {
			ajouter(typ+":"+a, libelle(a, nom, modele, strings.ToUpper(typ)), groupe)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	cs, err := candidatsDe(ctx, d, siteID, boitierID, false)
	if err != nil {
		return nil, err
	}
	groupe = i18n.TC(ctx, "equipements.group.candidates")
	for _, c := range cs {
		for _, typ := range c.types() {
			ajouter(typ+":"+c.Adresse, libelle(c.Adresse, c.Nom, c.Fabricant, strings.ToUpper(typ)), groupe)
		}
	}
	return l, nil
}

// EquipementDe rend l'équipement lu (non candidat) que désigne la
// connexion du boîtier dans un formulaire, si u voit le boîtier : le
// dernier vu sur ce port console, ou à cette adresse sur le boîtier ou son
// site. 0 : aucun.
func EquipementDe(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, connexion string) (int64, error) {
	var siteID sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&siteID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var site *int64
	if siteID.Valid {
		site = &siteID.Int64
	}
	if !auth.PeutVoirSite(u, site) {
		return 0, nil
	}
	tx, err := d.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	id, err := resoudre(ctx, tx, origine{boitierID: boitierID, siteID: siteID, connexion: connexion})
	tx.Rollback()
	if err != nil || id == 0 {
		return 0, err
	}
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM equipements WHERE id = ? AND candidat = 0`, id).Scan(&n); err != nil || n == 0 {
		return 0, err
	}
	return id, nil
}

// types rend les connexions proposées pour le candidat : selon ses ports
// ouverts (scan), sinon ssh et telnet.
func (c candidat) types() []string {
	if c.Ports == "" {
		return []string{"ssh", "telnet"}
	}
	var l []string
	for _, p := range strings.Split(c.Ports, ",") {
		switch strings.TrimSpace(p) {
		case "22":
			l = append(l, "ssh")
		case "23":
			l = append(l, "telnet")
		}
	}
	return l
}

// candidatsDe rend les candidats non retirés du site (ou du boîtier sans
// site), triés par adresse ; tous : rattachés compris.
func candidatsDe(ctx context.Context, d *app.Deps, siteID sql.NullInt64, boitierID int64, tous bool) ([]candidat, error) {
	q := `SELECT id, site_id, IFNULL(boitier_id, 0), adresse, IFNULL(mac, ''), IFNULL(fabricant, ''), IFNULL(banniere, ''), IFNULL(nom, ''),
		source, IFNULL(ports, ''), vu_le, equipement_id FROM candidats
		WHERE retire_le IS NULL AND (site_id = ? OR (site_id IS NULL AND ? IS NULL AND boitier_id = ?))`
	if !tous {
		q += ` AND equipement_id IS NULL`
	}
	var l []candidat
	err := parcourir(ctx, d, q, []any{siteID, siteID, boitierID}, func(rows *sql.Rows) error {
		var c candidat
		if err := rows.Scan(&c.ID, &c.SiteID, &c.BoitierID, &c.Adresse, &c.MAC, &c.Fabricant, &c.Banniere, &c.Nom,
			&c.Source, &c.Ports, &c.VuLe, &c.EquipementID); err != nil {
			return err
		}
		l = append(l, c)
		return nil
	})
	slices.SortStableFunc(l, func(a, b candidat) int {
		x, _ := netip.ParseAddr(a.Adresse)
		y, _ := netip.ParseAddr(b.Adresse)
		if c := x.Compare(y); c != 0 {
			return c
		}
		return int(a.ID - b.ID)
	})
	return l, err
}

// Interface est une interface lue sur l'équipement (@interface).
type Interface struct {
	Nom, Etat, Mode, VLAN, PoE, Description string
}

// active, acces, trunk et poe lisent les valeurs des scripts (IOS ou
// normalisées).
func (i Interface) active() bool {
	return slices.Contains([]string{"up", "connected", "actif"}, strings.ToLower(i.Etat))
}

func (i Interface) acces() bool {
	return slices.Contains([]string{"access", "acces", "accès", "static access"}, strings.ToLower(i.Mode))
}

func (i Interface) trunk() bool { return strings.EqualFold(i.Mode, "trunk") }

func (i Interface) poe() bool {
	v := strings.ToLower(i.PoE)
	return v != "" && !slices.Contains([]string{"non", "no", "off", "0", "false", "n/a", "-", "never"}, v)
}

// garde dit si l'interface passe le filtre (poe, acces, trunk, actifs,
// « vlan: N », cumulables par virgule) ; un filtre inconnu ne garde rien.
func (i Interface) garde(filtre string) bool {
	for _, f := range strings.Split(filtre, ",") {
		f = strings.ToLower(strings.TrimSpace(f))
		ok := true
		switch {
		case f == "":
		case f == "poe":
			ok = i.poe()
		case f == "acces" || f == "accès":
			ok = i.acces()
		case f == "trunk":
			ok = i.trunk()
		case f == "actifs":
			ok = i.active()
		case strings.HasPrefix(f, "vlan:"):
			ok = strings.TrimSpace(strings.TrimPrefix(f, "vlan:")) == strings.TrimSpace(i.VLAN)
		default:
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

// derniereLecture rend l'heure de la lecture la plus récente de la table
// d'instantané (equipement_interfaces, equipement_vlans,
// equipement_voisins) ; 0 : jamais lue.
func derniereLecture(ctx context.Context, d *app.Deps, table string, equipementID int64) (int64, error) {
	var lu sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT MAX(lu_le) FROM `+table+` WHERE equipement_id = ?`, equipementID).Scan(&lu)
	return lu.Int64, err
}

// interfacesLues rend les interfaces de la dernière lecture et son heure.
func interfacesLues(ctx context.Context, d *app.Deps, equipementID int64) ([]Interface, int64, error) {
	lu, err := derniereLecture(ctx, d, "equipement_interfaces", equipementID)
	if err != nil || lu == 0 {
		return nil, 0, err
	}
	var l []Interface
	err = parcourir(ctx, d, `SELECT nom, IFNULL(etat, ''), IFNULL(mode, ''), IFNULL(vlan, ''), IFNULL(poe, ''), IFNULL(description, '')
		FROM equipement_interfaces WHERE equipement_id = ? AND lu_le = ? ORDER BY rowid`, []any{equipementID, lu}, func(rows *sql.Rows) error {
		var i Interface
		if err := rows.Scan(&i.Nom, &i.Etat, &i.Mode, &i.VLAN, &i.PoE, &i.Description); err != nil {
			return err
		}
		l = append(l, i)
		return nil
	})
	return l, lu, err
}

// Interfaces rend les interfaces de la dernière lecture de l'équipement,
// filtrées (poe, acces, trunk, actifs, « vlan: N », cumulables par
// virgule), avec description et état dans le libellé, et l'heure de la
// lecture (zéro : jamais lue).
func Interfaces(ctx context.Context, d *app.Deps, equipementID int64, filtre string) ([]formulaire.Option, time.Time, error) {
	l, lu, err := interfacesLues(ctx, d, equipementID)
	if err != nil || lu == 0 {
		return nil, time.Time{}, err
	}
	var o []formulaire.Option
	for _, i := range l {
		if i.garde(filtre) {
			o = append(o, formulaire.Option{Valeur: i.Nom, Libelle: libelle(i.Nom, i.Description, i.Etat)})
		}
	}
	return o, time.Unix(lu, 0), nil
}

// VLAN est un VLAN lu sur l'équipement (@vlan).
type VLAN struct {
	ID  int
	Nom string
}

func vlansLus(ctx context.Context, d *app.Deps, equipementID int64) ([]VLAN, int64, error) {
	lu, err := derniereLecture(ctx, d, "equipement_vlans", equipementID)
	if err != nil || lu == 0 {
		return nil, 0, err
	}
	var l []VLAN
	err = parcourir(ctx, d, `SELECT id, IFNULL(nom, '') FROM equipement_vlans WHERE equipement_id = ? AND lu_le = ? ORDER BY id, rowid`,
		[]any{equipementID, lu}, func(rows *sql.Rows) error {
			var v VLAN
			if err := rows.Scan(&v.ID, &v.Nom); err != nil {
				return err
			}
			if !slices.ContainsFunc(l, func(x VLAN) bool { return x.ID == v.ID }) {
				l = append(l, v)
			}
			return nil
		})
	return l, lu, err
}

// VLANs rend les VLAN de la dernière lecture de l'équipement et l'heure de
// la lecture (zéro : jamais lue).
func VLANs(ctx context.Context, d *app.Deps, equipementID int64) ([]formulaire.Option, time.Time, error) {
	l, lu, err := vlansLus(ctx, d, equipementID)
	if err != nil || lu == 0 {
		return nil, time.Time{}, err
	}
	var o []formulaire.Option
	for _, v := range l {
		id := strconv.Itoa(v.ID)
		o = append(o, formulaire.Option{Valeur: id, Libelle: libelle(id, v.Nom)})
	}
	return o, time.Unix(lu, 0), nil
}

func parcourir(ctx context.Context, d *app.Deps, q string, args []any, f func(*sql.Rows) error) error {
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
