package equipements

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// candidat est un hôte « à identifier » : hôte du scan avec SSH ou
// telnet ouvert, voisin CDP/LLDP, ajout manuel.
type candidat struct {
	ID                                     int64
	SiteID                                 sql.NullInt64
	BoitierID                              int64
	Adresse, MAC, Fabricant, Banniere, Nom string
	Source, Ports                          string
	VuLe                                   sql.NullInt64
	EquipementID                           sql.NullInt64
}

// Refus de l'ajout manuel.
var (
	ErrAdresse    = errors.New("equipements: adresse IPv4 privée attendue")
	ErrDejaConnue = errors.New("equipements: adresse déjà connue sur le site")
)

// noterCandidat ajoute ou rafraîchit un candidat découvert (scan, cdp,
// lldp) : rien si l'adresse est déjà celle d'un équipement du site ou du
// boîtier ; un candidat de même source et de même adresse, non retiré, est
// mis à jour (valeurs non vides).
func noterCandidat(ctx context.Context, tx *sql.Tx, c candidat, quand int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM equipement_connexions x JOIN equipements e ON e.id = x.equipement_id
		WHERE x.adresse = ? AND (x.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))`, c.Adresse, c.BoitierID, c.SiteID).Scan(&n); err != nil || n > 0 {
		return err
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM candidats WHERE adresse = ? AND source = ? AND retire_le IS NULL
		AND (site_id = ? OR (site_id IS NULL AND ? IS NULL AND boitier_id = ?)) ORDER BY id LIMIT 1`,
		c.Adresse, c.Source, c.SiteID, c.SiteID, c.BoitierID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO candidats (site_id, boitier_id, adresse, mac, fabricant, banniere, nom, source, ports, vu_le)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)`,
			c.SiteID, c.BoitierID, c.Adresse, c.MAC, c.Fabricant, c.Banniere, c.Nom, c.Source, c.Ports, quand)
		return err
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE candidats SET boitier_id = ?, mac = COALESCE(NULLIF(?, ''), mac), fabricant = COALESCE(NULLIF(?, ''), fabricant),
		banniere = COALESCE(NULLIF(?, ''), banniere), nom = COALESCE(NULLIF(?, ''), nom), ports = COALESCE(NULLIF(?, ''), ports),
		vu_le = MAX(IFNULL(vu_le, 0), ?) WHERE id = ?`,
		c.BoitierID, c.MAC, c.Fabricant, c.Banniere, c.Nom, c.Ports, quand, id)
	return err
}

// synchroniser range en candidats ce que le boîtier a découvert : ses
// voisins CDP/LLDP (état du boîtier) et les hôtes de son dernier scan avec
// le port 22 ou 23 ouvert (fabricant par l'OUI, bannière).
func synchroniser(ctx context.Context, d *app.Deps, boitierID int64) error {
	var siteID sql.NullInt64
	var brut sql.NullString
	err := d.DB.QueryRowContext(ctx, `SELECT site_id, reseau_json FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&siteID, &brut)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var reseau agentproto.Reseau
	if brut.Valid {
		json.Unmarshal([]byte(brut.String), &reseau) // illisible : aucun voisin
	}
	voisins := slices.Clone(reseau.Voisins)
	if reseau.Voisin != nil && !slices.Contains(voisins, *reseau.Voisin) {
		voisins = append(voisins, *reseau.Voisin)
	}
	hotes, finiLe := dernierScan(ctx, d, boitierID)
	if len(voisins) == 0 && len(hotes) == 0 {
		return nil
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	for _, v := range voisins {
		vu := v.Vu
		if vu <= 0 || vu > maintenant {
			vu = maintenant
		}
		if err := candidatVoisin(ctx, tx, siteID, boitierID, voisin{v.Nom, v.Modele, v.Adresse, v.Protocole}, vu); err != nil {
			return err
		}
	}
	for _, h := range hotes {
		a, ok := adresse(h.IP)
		if !ok {
			continue
		}
		var ports []string
		for _, p := range []int{22, 23} {
			if slices.Contains(h.Ports, p) {
				ports = append(ports, strconv.Itoa(p))
			}
		}
		if len(ports) == 0 {
			continue
		}
		if err := noterCandidat(ctx, tx, candidat{SiteID: siteID, BoitierID: boitierID, Adresse: a, MAC: tronquer(h.MAC, 64),
			Fabricant: tronquer(h.Fabricant, 200), Banniere: tronquer(h.Banniere, 200), Nom: tronquer(h.Nom, 200), Source: "scan",
			Ports: strings.Join(ports, ",")}, finiLe); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// dernierScan rend les hôtes du dernier scan réussi du boîtier (outils) et
// l'heure de sa fin.
func dernierScan(ctx context.Context, d *app.Deps, boitierID int64) ([]agentproto.HoteScan, int64) {
	var scelle []byte
	var fini sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT resultat, fini_le FROM outils_executions WHERE boitier_id = ? AND type = 'scan'
		AND resultat IS NOT NULL AND erreur IS NULL ORDER BY fini_le DESC, rowid DESC LIMIT 1`, boitierID).Scan(&scelle, &fini)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("equipements: dernier scan du boîtier %d : %v", boitierID, err)
		}
		return nil, 0
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return nil, 0
	}
	var r agentproto.ResultatOutil
	if json.Unmarshal(clair, &r) != nil {
		return nil, 0
	}
	return r.Hotes, fini.Int64
}

// adressePrivee rend l'adresse IPv4 privée s (10.0.0.0/8, 172.16.0.0/12,
// 192.168.0.0/16) normalisée ; faux pour tout le reste : nom d'hôte (il
// se résout où le veut celui qui tient le DNS), IPv6 même mappée,
// publique, loopback, link-local, multicast, non spécifiée.
func adressePrivee(s string) (string, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !a.Is4() || !a.IsPrivate() {
		return "", false
	}
	return a.String(), true
}

// ajouterManuel ajoute à la main un équipement à l'adresse a sur le site
// (nom libre) : un candidat manuel, qui déclare l'adresse (décision du
// 04/12 : un humain qui ajoute l'équipement déclare) jusqu'à son retrait.
// Un identifiant du coffre peut partir vers elle : réservé à l'admin et
// au technicien du site (PeutAjouter, ErrInterdit ; l'élévation est
// exigée par la route), adresse IPv4 privée seulement (ErrAdresse, red
// team J6). Journalisé.
func ajouterManuel(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, brute, nom string) error {
	if !PeutAjouter(u, siteID) {
		return ErrInterdit
	}
	a, ok := adressePrivee(brute)
	if !ok {
		return ErrAdresse
	}
	nom = tronquer(strings.TrimSpace(nom), 200)
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM candidats WHERE site_id = ? AND adresse = ? AND source = 'manuel' AND retire_le IS NULL`,
		siteID, a).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrDejaConnue
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO candidats (site_id, adresse, nom, source, ajoute_par, vu_le) VALUES (?, ?, ?, 'manuel', ?, ?)`,
		siteID, a, nom, u.ID, time.Now().Unix()); err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "equipements.audit.added", strings.TrimSpace(a+" "+nom)); err != nil {
		log.Printf("equipements: journal : %v", err)
	}
	return nil
}

// PeutAjouter dit si u peut ajouter un équipement à la main sur le site,
// ou y retirer un candidat : admin, ou technicien de ce site.
func PeutAjouter(u *app.Utilisateur, siteID int64) bool {
	return auth.PeutAgir(u, &siteID)
}

// retirer retire un candidat du site (retire_le) : il n'est plus proposé
// ni, s'il était manuel, déclaré. Même contrôle que l'ajout à la main :
// admin ou technicien du site (PeutAjouter, ErrInterdit ; l'élévation
// est exigée par la route). Faux s'il n'existe pas sur ce site.
// Journalisé.
func retirer(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID, id int64) (bool, error) {
	if !PeutAjouter(u, siteID) {
		return false, ErrInterdit
	}
	var a string
	err := d.DB.QueryRowContext(ctx, `SELECT adresse FROM candidats WHERE id = ? AND site_id = ? AND retire_le IS NULL`, id, siteID).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE candidats SET retire_le = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return false, err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "equipements.audit.removed", a); err != nil {
		log.Printf("equipements: journal : %v", err)
	}
	return true, nil
}
