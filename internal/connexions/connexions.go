// Package connexions porte les connexions d'un boîtier : ses consoles
// (ports_console) et les adresses SSH déclarées à la main
// (connexions_declarees), avec le nom lu sur l'invite de l'équipement et
// le nom choisi par un humain, jamais écrasé par un nom lu. Les adresses
// déclarées, avec les consoles, sont les seules cibles d'un secret du
// coffre (executions.declarees) ; un nom lu ne déclare rien.
package connexions

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// TailleNomChoisi borne un nom choisi, en caractères.
const TailleNomChoisi = 64

var (
	// ErrInconnue : boîtier ou connexion introuvable, révoqué, ou hors des
	// sites de l'utilisateur (rien n'est révélé).
	ErrInconnue = errors.New("connexions: connexion inconnue")
	// ErrInterdit : boîtier visible, mais l'utilisateur n'agit pas sur son
	// site (PeutAgir).
	ErrInterdit = errors.New("connexions: interdit")
	// ErrNom : nom vide, trop long ou avec un caractère de contrôle ; nom
	// lu qui n'est pas un nom d'hôte (invite.Propre).
	ErrNom = errors.New("connexions: nom refusé")
	// ErrAdresse : adresse autre qu'IPv4 privée, ou port hors 1–65535.
	ErrAdresse = errors.New("connexions: adresse refusée")
	// ErrDejaDeclaree : adresse déjà déclarée sur le boîtier.
	ErrDejaDeclaree = errors.New("connexions: adresse déjà déclarée")
)

// Connexion est une console ou une adresse déclarée d'un boîtier.
type Connexion struct {
	Valeur                      string // console:console1 | ssh:192.0.2.10
	Type, Nom, NomLu, NomChoisi string // Nom : nom affiché
	Numero                      int    // console seulement
	Adresse                     string // ssh, telnet
	Port                        int
	Etat                        string // on | idle | none
}

// Liste rend les consoles du boîtier (par numéro) puis ses adresses
// déclarées non retirées (par ordre d'ajout). Nom affiché : nom choisi,
// sinon nom lu, sinon « Console N » ou l'adresse. État d'une console :
// on (l'équipement répond), idle (adaptateur branché, muet), none (sans
// adaptateur) ; d'une adresse : idle.
func Liste(ctx context.Context, d *app.Deps, boitierID int64) ([]Connexion, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT port_id, IFNULL(nom_lu, ''), IFNULL(nom_choisi, ''), IFNULL(adaptateur, 0), IFNULL(repond, 0)
		FROM ports_console WHERE boitier_id = ?`, boitierID)
	if err != nil {
		return nil, err
	}
	var consoles []Connexion
	for rows.Next() {
		var c Connexion
		var port string
		var adaptateur, repond bool
		if err := rows.Scan(&port, &c.NomLu, &c.NomChoisi, &adaptateur, &repond); err != nil {
			rows.Close()
			return nil, err
		}
		c.Valeur, c.Type = "console:"+port, "console"
		c.Numero, _ = strconv.Atoi(strings.TrimPrefix(port, "console"))
		switch {
		case !adaptateur:
			c.Etat = "none"
		case repond:
			c.Etat = "on"
		default:
			c.Etat = "idle"
		}
		c.Nom = nomAffiche(c.NomChoisi, c.NomLu, i18n.TC(ctx, "connexions.console", c.Numero))
		consoles = append(consoles, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Par numéro : console10 après console9.
	slices.SortStableFunc(consoles, func(a, b Connexion) int { return a.Numero - b.Numero })

	rows, err = d.DB.QueryContext(ctx, `SELECT type, adresse, port, IFNULL(nom_lu, ''), IFNULL(nom_choisi, '') FROM connexions_declarees
		WHERE boitier_id = ? AND retiree_le IS NULL ORDER BY id`, boitierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	l := consoles
	for rows.Next() {
		var c Connexion
		if err := rows.Scan(&c.Type, &c.Adresse, &c.Port, &c.NomLu, &c.NomChoisi); err != nil {
			return nil, err
		}
		c.Valeur, c.Etat = c.Type+":"+c.Adresse, "idle"
		c.Nom = nomAffiche(c.NomChoisi, c.NomLu, c.Adresse)
		l = append(l, c)
	}
	return l, rows.Err()
}

// NomDe rend le nom affiché de la connexion port (« console1 »,
// « ssh:192.0.2.10 ») d'après ses noms choisi et lu, comme Liste : nom
// choisi, sinon lu, sinon « Console N » ou l'adresse.
func NomDe(ctx context.Context, port, choisi, lu string) string {
	defaut := port
	if n, ok := strings.CutPrefix(port, "console"); ok {
		if numero, err := strconv.Atoi(n); err == nil {
			defaut = i18n.TC(ctx, "connexions.console", numero)
		}
	} else if _, adresse, ok := strings.Cut(port, ":"); ok {
		defaut = adresse
	}
	return nomAffiche(choisi, lu, defaut)
}

func nomAffiche(choisi, lu, defaut string) string {
	switch {
	case choisi != "":
		return choisi
	case lu != "":
		return lu
	}
	return defaut
}

// Declarees rend les adresses déclarées non retirées du boîtier non
// révoqué, « ssh:<adresse> » ou « telnet:<adresse> » : avec ses consoles,
// seules cibles d'un secret du coffre. Rien d'autre ne déclare (ni nom
// lu, ni adresse vue sur le réseau).
func Declarees(ctx context.Context, d *app.Deps, boitierID int64) ([]string, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT c.type, c.adresse FROM connexions_declarees c JOIN boitiers b ON b.id = c.boitier_id
		WHERE c.boitier_id = ? AND c.retiree_le IS NULL AND b.revoque_le IS NULL ORDER BY c.id`, boitierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var typ, adresse string
		if err := rows.Scan(&typ, &adresse); err != nil {
			return nil, err
		}
		a, err := netip.ParseAddr(adresse)
		if err != nil {
			continue
		}
		v := typ + ":" + a.String()
		if !slices.Contains(l, v) {
			l = append(l, v)
		}
	}
	return l, rows.Err()
}

// cible est une connexion désignée par sa valeur : port console, ou type
// et adresse normalisée.
type cible struct {
	console      bool
	port         string // console
	typ, adresse string // ssh, telnet
}

// lireValeur lit « console:consoleN », « ssh:<adresse> » ou
// « telnet:<adresse> » ; ok faux sinon.
func lireValeur(v string) (cible, bool) {
	typ, reste, ok := strings.Cut(v, ":")
	if !ok || reste == "" {
		return cible{}, false
	}
	switch typ {
	case "console":
		if n, err := strconv.Atoi(strings.TrimPrefix(reste, "console")); err != nil || n < 1 || reste != "console"+strconv.Itoa(n) {
			return cible{}, false
		}
		return cible{console: true, port: reste}, true
	case "ssh", "telnet":
		a, err := netip.ParseAddr(reste)
		if err != nil || a.Zone() != "" {
			return cible{}, false
		}
		return cible{typ: typ, adresse: a.String()}, true
	}
	return cible{}, false
}

// boitierPour contrôle que u agit sur le boîtier : ErrInconnue s'il est
// introuvable, révoqué ou hors des sites que u voit, ErrInterdit si u ne
// peut pas agir sur son site (auth.PeutAgir : boîtier sans site, admin
// seulement).
func boitierPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) error {
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&site)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInconnue
	}
	if err != nil {
		return err
	}
	var s *int64
	if site.Valid {
		s = &site.Int64
	}
	if !auth.PeutVoirSite(u, s) {
		return ErrInconnue
	}
	if !auth.PeutAgir(u, s) {
		return ErrInterdit
	}
	return nil
}

// adressesPour contrôle que u voit le boîtier et a l'un des droits
// donnés (M1 de l'audit v1 : une adresse déclarée reçoit des secrets du
// coffre), ErrInterdit sinon. Déclarer une adresse SSH : adresses.gerer
// ou ssh.libre ; la retirer, accepter une clé d'hôte changée :
// adresses.gerer.
func adressesPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, codes ...string) error {
	if err := boitierPour(ctx, d, u, boitierID); err != nil {
		return err
	}
	if !u.PeutUn(codes...) {
		return ErrInterdit
	}
	return nil
}

// nommer pose nom_choisi (nil : efface) sur la connexion active ; faux si
// aucune ligne ne correspond.
func nommer(ctx context.Context, d *app.Deps, boitierID int64, c cible, nom any) (bool, error) {
	var res sql.Result
	var err error
	if c.console {
		res, err = d.DB.ExecContext(ctx, `UPDATE ports_console SET nom_choisi = ? WHERE boitier_id = ? AND port_id = ?`, nom, boitierID, c.port)
	} else {
		res, err = d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET nom_choisi = ?
			WHERE boitier_id = ? AND type = ? AND adresse = ? AND retiree_le IS NULL`, nom, boitierID, c.typ, c.adresse)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Renommer donne à la connexion un nom choisi (64 caractères au plus,
// sans caractère de contrôle), affiché à la place du nom lu, qui reste.
// Admin ou technicien du site (auth.PeutAgir). Journalisé.
func Renommer(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, valeur, nom string) error {
	if err := boitierPour(ctx, d, u, boitierID); err != nil {
		return err
	}
	c, ok := lireValeur(valeur)
	if !ok {
		return ErrInconnue
	}
	nom = strings.TrimSpace(nom)
	if nom == "" || !utf8.ValidString(nom) || utf8.RuneCountInString(nom) > TailleNomChoisi || strings.IndexFunc(nom, unicode.IsControl) >= 0 {
		return ErrNom
	}
	ok, err := nommer(ctx, d, boitierID, c, nom)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInconnue
	}
	journaliser(ctx, d, u, boitierID, "connexions.audit.renamed", valeur+" "+nom)
	return nil
}

// RevenirAuNomLu efface le nom choisi : le nom lu est de nouveau affiché.
// Mêmes droits que Renommer. Journalisé.
func RevenirAuNomLu(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, valeur string) error {
	if err := boitierPour(ctx, d, u, boitierID); err != nil {
		return err
	}
	c, ok := lireValeur(valeur)
	if !ok {
		return ErrInconnue
	}
	ok, err := nommer(ctx, d, boitierID, c, nil)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInconnue
	}
	journaliser(ctx, d, u, boitierID, "connexions.audit.name_reset", valeur)
	return nil
}

// AjouterSSH déclare l'adresse SSH a:port sur le boîtier : un secret du
// coffre peut désormais y partir. Droit adresses.gerer ou ssh.libre ;
// l'élévation est exigée par la route. Adresse IPv4 privée seulement
// (agentproto.AdressePrivee, la règle que l'agent applique), comme
// l'ajout à la main de la 0.6 (ErrAdresse) ; une adresse par type et par
// boîtier (ErrDejaDeclaree). Journalisé.
func AjouterSSH(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, a netip.Addr, port int) (int64, error) {
	if err := adressesPour(ctx, d, u, boitierID, droits.AdressesGerer, droits.SSHLibre); err != nil {
		return 0, err
	}
	if !a.Is4() || !agentproto.AdressePrivee(a) || port < 1 || port > 65535 {
		return 0, ErrAdresse
	}
	adresse := a.String()
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM connexions_declarees WHERE boitier_id = ? AND type = 'ssh' AND adresse = ? AND retiree_le IS NULL`,
		boitierID, adresse).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, ErrDejaDeclaree
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_par, ajoutee_le) VALUES (?, 'ssh', ?, ?, ?, ?)`,
		boitierID, adresse, port, u.ID, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	journaliser(ctx, d, u, boitierID, "connexions.audit.added", "ssh:"+adresse+" "+strconv.Itoa(port))
	return id, nil
}

// Retirer retire une adresse déclarée (retiree_le) : la ligne reste, mais
// l'adresse n'est plus listée ni déclarée. Une console ne se retire pas
// (ErrInconnue). Droit adresses.gerer, élévation exigée par la
// route. Journalisé.
func Retirer(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, valeur string) error {
	if err := adressesPour(ctx, d, u, boitierID, droits.AdressesGerer); err != nil {
		return err
	}
	c, ok := lireValeur(valeur)
	if !ok || c.console {
		return ErrInconnue
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET retiree_le = ?
		WHERE boitier_id = ? AND type = ? AND adresse = ? AND retiree_le IS NULL`, time.Now().Unix(), boitierID, c.typ, c.adresse)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrInconnue
		}
		return err
	}
	journaliser(ctx, d, u, boitierID, "connexions.audit.retired", valeur)
	return nil
}

// NoterNomLu note le nom d'hôte lu sur l'invite de la connexion (agent
// 0.7.0, flux d'une console ou d'une session SSH) : voir NoterNomLuDans.
func NoterNomLu(ctx context.Context, d *app.Deps, boitierID int64, valeur, nom string) error {
	return NoterNomLuDans(ctx, d.DB, boitierID, valeur, nom)
}

func journaliser(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, action, detail string) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &boitierID, action, detail); err != nil {
		log.Printf("connexions: journal : %v", err)
	}
}
