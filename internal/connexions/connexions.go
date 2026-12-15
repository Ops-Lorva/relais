// Package connexions carries a box's connections: its consoles
// (ports_console) and the SSH and telnet addresses declared by hand
// (connexions_declarees), with the name read from the device's prompt and
// the name chosen by a human, never overwritten by a read name. The
// declared addresses, with the consoles, are the only targets of a vault
// secret (executions.declarees); a read name declares nothing.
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

// TailleNomChoisi bounds a chosen name, in characters.
const TailleNomChoisi = 64

var (
	// ErrInconnue: box or connection not found, revoked, or outside the
	// user's sites (nothing is revealed).
	ErrInconnue = errors.New("connexions: connexion inconnue")
	// ErrInterdit: box visible, but the user does not act on its site
	// (PeutAgir).
	ErrInterdit = errors.New("connexions: interdit")
	// ErrNom: empty name, too long or with a control character; read name
	// that is not a host name (invite.Propre).
	ErrNom = errors.New("connexions: nom refusé")
	// ErrAdresse: address other than private IPv4, or port outside 1–65535.
	ErrAdresse = errors.New("connexions: adresse refusée")
	// ErrDejaDeclaree: address already declared on the box.
	ErrDejaDeclaree = errors.New("connexions: adresse déjà déclarée")
)

// Connexion is a console or a declared address of a box.
type Connexion struct {
	Valeur                      string // console:console1 | ssh:192.0.2.10
	Type, Nom, NomLu, NomChoisi string // Nom: displayed name
	Numero                      int    // console only
	Adresse                     string // ssh, telnet
	Port                        int
	Etat                        string // on | idle | none
	// Command access of a declared address (SetCommandAccess): Platform
	// "" when none is set, CredentialID 0 and Credential "" when none is
	// attached.
	Platform     string
	CredentialID int64
	Credential   string
}

// Liste returns the box's consoles (by number) then its non-removed
// declared addresses (in order of addition). Displayed name: chosen name,
// otherwise read name, otherwise "Console N" or the address. State of a
// console: on (the device answers), idle (adapter plugged in, silent),
// none (no adapter); of an address: idle.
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
	// By number: console10 after console9.
	slices.SortStableFunc(consoles, func(a, b Connexion) int { return a.Numero - b.Numero })

	rows, err = d.DB.QueryContext(ctx, `SELECT c.type, c.adresse, c.port, IFNULL(c.nom_lu, ''), IFNULL(c.nom_choisi, ''), c.platform,
		IFNULL(c.credential_id, 0), IFNULL(i.nom, '') FROM connexions_declarees c LEFT JOIN identifiants i ON i.id = c.credential_id
		WHERE c.boitier_id = ? AND c.retiree_le IS NULL ORDER BY c.id`, boitierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	l := consoles
	for rows.Next() {
		var c Connexion
		if err := rows.Scan(&c.Type, &c.Adresse, &c.Port, &c.NomLu, &c.NomChoisi, &c.Platform, &c.CredentialID, &c.Credential); err != nil {
			return nil, err
		}
		c.Valeur, c.Etat = c.Type+":"+c.Adresse, "idle"
		c.Nom = nomAffiche(c.NomChoisi, c.NomLu, c.Adresse)
		l = append(l, c)
	}
	return l, rows.Err()
}

// NomDe returns the displayed name of connection port ("console1",
// "ssh:192.0.2.10") from its chosen and read names, like Liste: chosen
// name, otherwise read, otherwise "Console N" or the address.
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

// Declarees returns the non-removed declared addresses of the non-revoked
// box, "ssh:<adresse>" or "telnet:<adresse>": with its consoles, the only
// targets of a vault secret. Nothing else declares (neither a read name
// nor an address seen on the network).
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

// cible is a connection designated by its value: console port, or type
// and normalised address.
type cible struct {
	console      bool
	port         string // console
	typ, adresse string // ssh, telnet
}

// lireValeur reads "console:consoleN", "ssh:<adresse>" or
// "telnet:<adresse>"; ok false otherwise.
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

// boitierPour checks that u acts on the box: ErrInconnue if it is not
// found, revoked or outside the sites u sees, ErrInterdit if u cannot act
// on its site (auth.PeutAgir: box without a site, admin only).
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

// adressesPour checks that u sees the box and has one of the given rights
// (M1 of the v1 audit: a declared address receives vault secrets),
// ErrInterdit otherwise. Declaring an SSH address: adresses.gerer or
// ssh.declare; removing it, accepting a changed host key: adresses.gerer.
func adressesPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, codes ...string) error {
	if err := boitierPour(ctx, d, u, boitierID); err != nil {
		return err
	}
	if !u.PeutUn(codes...) {
		return ErrInterdit
	}
	return nil
}

// nommer sets nom_choisi (nil: clears) on the active connection; false if
// no row matches.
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

// Renommer gives the connection a chosen name (64 characters at most,
// without a control character), displayed instead of the read name, which
// stays. Admin or technician of the site (auth.PeutAgir). Logged.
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

// RevenirAuNomLu clears the chosen name: the read name is displayed
// again. Same rights as Renommer. Logged.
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

// AjouterSSH declares SSH address a:port on the box: a vault secret can
// now go there. Right adresses.gerer or ssh.declare; elevation is required
// by the route. Any address the box may reach, private or public, IPv4
// or IPv6 (agentproto.AdresseJoignable, the rule the agent applies; an
// agent older than 1.7.0 only reaches private ones), ErrAdresse
// otherwise; one address per type and per box (ErrDejaDeclaree). Logged.
func AjouterSSH(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, a netip.Addr, port int) (int64, error) {
	return addAddress(ctx, d, u, boitierID, "ssh", a, port, "connexions.audit.added")
}

// addAddress declares address a:port of type kind (ssh, telnet) on the
// box, logged under action: see AjouterSSH.
func addAddress(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, kind string, a netip.Addr, port int, action string) (int64, error) {
	if err := adressesPour(ctx, d, u, boitierID, droits.AdressesGerer, droits.SSHDeclare); err != nil {
		return 0, err
	}
	if !agentproto.AdresseJoignable(a) || port < 1 || port > 65535 {
		return 0, ErrAdresse
	}
	adresse := a.String()
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM connexions_declarees WHERE boitier_id = ? AND type = ? AND adresse = ? AND retiree_le IS NULL`,
		boitierID, kind, adresse).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, ErrDejaDeclaree
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_par, ajoutee_le) VALUES (?, ?, ?, ?, ?, ?)`,
		boitierID, kind, adresse, port, u.ID, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	journaliser(ctx, d, u, boitierID, action, kind+":"+adresse+" "+strconv.Itoa(port))
	return id, nil
}

// Retirer removes a declared address (retiree_le): the row stays, but the
// address is no longer listed nor declared. A console is not removed
// (ErrInconnue). Right adresses.gerer, elevation required by the route.
// Logged.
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

// NoterNomLu records the host name read from the connection's prompt
// (agent 0.7.0, stream of a console or of an SSH session): see
// NoterNomLuDans.
func NoterNomLu(ctx context.Context, d *app.Deps, boitierID int64, valeur, nom string) error {
	return NoterNomLuDans(ctx, d.DB, boitierID, valeur, nom)
}

func journaliser(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, action, detail string) {
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &boitierID, action, detail); err != nil {
		log.Printf("connexions: journal : %v", err)
	}
}
