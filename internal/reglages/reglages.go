package reglages

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // fuseaux validés sans dépendre de /usr/share/zoneinfo

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Clés de la table reglages.
const (
	cleWifiNom    = "wifi_nom"
	cleWifiMdp    = "wifi_mdp" // chiffré
	cleSSHMdp     = "ssh_mdp"
	cleWebReseau  = "web_reseau_client"
	cleMajAgent   = "maj_agent"
	cleFuseau     = "fuseau"
	cleNTP        = "ntp"
	cleDNS        = "dns_secours"
	cleTunnelRes  = "tunnel_reseau"
	cleTunnelPort = "tunnel_port"
)

// Fuseaux est la liste fixe des fuseaux proposés.
var Fuseaux = []string{"Europe/Paris", "Europe/Brussels", "Europe/Zurich", "Europe/London",
	"America/Montreal", "America/New_York", "America/Chicago", "America/Los_Angeles", "UTC"}

var defauts = map[string]string{
	cleWifiNom:    "Relais",
	cleSSHMdp:     "0",
	cleWebReseau:  "technicien",
	cleMajAgent:   "auto",
	cleFuseau:     "Europe/Paris",
	cleNTP:        "pool.ntp.org",
	cleDNS:        "1.1.1.1,9.9.9.9",
	cleTunnelRes:  "10.77.0.0/24",
	cleTunnelPort: "51820",
}

// etat est l'ensemble des réglages, secrets compris.
type etat struct {
	Version         int64
	WifiNom         string
	SSHMdp          bool
	WebReseauClient string
	MajAgent        string
	Fuseau          string
	NTP             string
	DNSSecours      string
	TunnelReseau    string
	TunnelPort      string

	wifiMdp string
}

// WifiMdpDefini dit si le mot de passe Wi‑Fi existe, sans le rendre.
func (e etat) WifiMdpDefini() bool { return e.wifiMdp != "" }

func (e *etat) poser(cle, v string) {
	switch cle {
	case cleWifiNom:
		e.WifiNom = v
	case cleWifiMdp:
		e.wifiMdp = v
	case cleSSHMdp:
		e.SSHMdp = v == "1"
	case cleWebReseau:
		e.WebReseauClient = v
	case cleMajAgent:
		e.MajAgent = v
	case cleFuseau:
		e.Fuseau = v
	case cleNTP:
		e.NTP = v
	case cleDNS:
		e.DNSSecours = v
	case cleTunnelRes:
		e.TunnelReseau = v
	case cleTunnelPort:
		e.TunnelPort = v
	}
}

// lire rend les réglages en base, complétés par les défauts. La version
// vaut 1 tant qu'aucun enregistrement n'a eu lieu : un boîtier neuf
// (reglages_version 0) n'est pas compté à jour.
func lire(ctx context.Context, d *app.Deps) (etat, error) {
	return lireDans(ctx, d, d.DB)
}

type requeteur interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func lireDans(ctx context.Context, d *app.Deps, db requeteur) (etat, error) {
	var e etat
	for k, v := range defauts {
		e.poser(k, v)
	}
	v, err := version(ctx, db)
	if err != nil {
		return etat{}, err
	}
	e.Version = v
	rows, err := db.QueryContext(ctx, `SELECT cle, valeur, chiffre FROM reglages`)
	if err != nil {
		return etat{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var cle string
		var valeur []byte
		var chiffre bool
		if err := rows.Scan(&cle, &valeur, &chiffre); err != nil {
			return etat{}, err
		}
		if chiffre {
			if valeur, err = d.Cles.Ouvrir(valeur); err != nil {
				return etat{}, fmt.Errorf("reglages: %s : %w", cle, err)
			}
		}
		e.poser(cle, string(valeur))
	}
	return e, rows.Err()
}

func version(ctx context.Context, db requeteur) (int64, error) {
	var v int64
	err := db.QueryRowContext(ctx, `SELECT CAST(valeur AS INTEGER) FROM meta WHERE cle = 'reglages_version'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) || err == nil && v < 1 {
		return 1, nil
	}
	return v, err
}

// Courants rend les réglages poussés aux boîtiers, secrets en clair.
func Courants(ctx context.Context, d *app.Deps) (agentproto.Reglages, error) {
	e, err := lire(ctx, d)
	if err != nil {
		return agentproto.Reglages{}, err
	}
	return e.message(), nil
}

func (e etat) message() agentproto.Reglages {
	dns := []string{}
	for _, s := range strings.Split(e.DNSSecours, ",") {
		if s = strings.TrimSpace(s); s != "" {
			dns = append(dns, s)
		}
	}
	return agentproto.Reglages{
		Version:         e.Version,
		WifiNom:         e.WifiNom,
		WifiMotDePasse:  e.wifiMdp,
		SSHMotDePasse:   e.SSHMdp,
		WebReseauClient: e.WebReseauClient,
		MajAgent:        e.MajAgent,
		Fuseau:          e.Fuseau,
		NTP:             e.NTP,
		DNSSecours:      dns,
	}
}

// valider lit le formulaire. Rend les valeurs à écrire (un secret vide est
// absent : inchangé), l'état à réafficher (sans secret saisi) et les
// erreurs, dans la langue de ctx.
func valider(ctx context.Context, f url.Values, e etat, verrou bool) (map[string]string, etat, []string) {
	v := map[string]string{}
	var errs []string
	g := func(cle string) string { return strings.TrimSpace(f.Get(cle)) }

	errs = validerWifi(ctx, v, g(cleWifiNom), f.Get(cleWifiMdp))
	v[cleSSHMdp] = "0"
	if f.Get(cleSSHMdp) == "1" {
		v[cleSSHMdp] = "1"
	}
	choix := func(cle, message string, permis ...string) {
		if s := g(cle); slices.Contains(permis, s) {
			v[cle] = s
		} else {
			errs = append(errs, message)
		}
	}
	choix(cleWebReseau, i18n.TC(ctx, "settings.error.web_access"), "non", "technicien", "tous")
	choix(cleMajAgent, i18n.TC(ctx, "settings.error.agent_updates"), "auto", "manuel")
	if fz := g(cleFuseau); !slices.Contains(Fuseaux, fz) {
		errs = append(errs, i18n.TC(ctx, "settings.error.timezone_list"))
	} else if _, err := time.LoadLocation(fz); err != nil {
		errs = append(errs, i18n.TC(ctx, "settings.error.timezone_unknown"))
	} else {
		v[cleFuseau] = fz
	}
	if ntp := g(cleNTP); !hoteOuIP(ntp) {
		errs = append(errs, i18n.TC(ctx, "settings.error.ntp"))
	} else {
		v[cleNTP] = ntp
	}
	if dns, ok := listeIP(g(cleDNS)); !ok {
		errs = append(errs, i18n.TC(ctx, "settings.error.dns"))
	} else {
		v[cleDNS] = dns
	}

	res, port := g(cleTunnelRes), g(cleTunnelPort)
	if res == "" {
		res = e.TunnelReseau
	}
	if port == "" {
		port = e.TunnelPort
	}
	switch {
	case (res != e.TunnelReseau || port != e.TunnelPort) && verrou:
		errs = append(errs, i18n.TC(ctx, "settings.error.tunnel_locked"))
	case !reseauTunnel(res):
		errs = append(errs, i18n.TC(ctx, "settings.error.tunnel_network"))
	default:
		v[cleTunnelRes] = res
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != port {
		errs = append(errs, i18n.TC(ctx, "settings.error.tunnel_port"))
	} else {
		v[cleTunnelPort] = port
	}

	saisi := e
	for _, cle := range []string{cleWifiNom, cleWebReseau, cleMajAgent, cleFuseau, cleNTP, cleDNS, cleTunnelRes, cleTunnelPort} {
		saisi.poser(cle, g(cle))
	}
	saisi.SSHMdp = v[cleSSHMdp] == "1"
	return v, saisi, errs
}

func asciiImprimable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// hoteOuIP accepte une adresse IP ou un nom d'hôte (RFC 1123).
func hoteOuIP(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	if s == "" || len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(s, "."), ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// listeIP normalise une liste d'IP séparées par des virgules ; vide accepté.
func listeIP(s string) (string, bool) {
	var l []string
	for _, a := range strings.Split(s, ",") {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		ip, err := netip.ParseAddr(a)
		if err != nil || ip.Zone() != "" {
			return "", false
		}
		l = append(l, ip.String())
	}
	return strings.Join(l, ","), true
}

// reseauTunnel accepte un réseau IPv4 privé, adresse de réseau, /16 à /28.
func reseauTunnel(s string) bool {
	p, err := netip.ParsePrefix(s)
	return err == nil && p.Addr().Is4() && p.Addr().IsPrivate() &&
		p.Bits() >= 16 && p.Bits() <= 28 && p.Masked() == p
}

// tunnelVerrouille dit si un boîtier a déjà une adresse dans le tunnel.
func tunnelVerrouille(ctx context.Context, d *app.Deps) (bool, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM boitiers WHERE ip_tunnel IS NOT NULL AND ip_tunnel != ''`).Scan(&n)
	return n > 0, err
}

// enregistrer écrit les valeurs (secrets scellés), passe à la version
// suivante, l'inscrit au journal sous la clé action (détail : « v<n> ») et
// la diffuse. Rend la nouvelle version.
func enregistrer(ctx context.Context, d *app.Deps, u *app.Utilisateur, valeurs map[string]string, action string) (int64, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	v, err := version(ctx, tx)
	if err != nil {
		return 0, err
	}
	v++
	for cle, val := range valeurs {
		var stocke any = val
		chiffre := 0
		if cle == cleWifiMdp {
			if stocke, err = d.Cles.Sceller([]byte(val)); err != nil {
				return 0, err
			}
			chiffre = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, ?)
			 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = excluded.chiffre`,
			cle, stocke, chiffre); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meta (cle, valeur) VALUES ('reglages_version', ?)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur`, v); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	var acteurID *int64
	acteur := "système"
	if u != nil {
		acteurID, acteur = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, action, fmt.Sprintf("v%d", v)); err != nil {
		return v, err
	}
	return v, diffuser(ctx, d)
}

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// motDePasse rend 16 caractères [A-Za-z0-9] tirés sans biais.
func motDePasse() (string, error) {
	var b strings.Builder
	octet := make([]byte, 1)
	for b.Len() < 16 {
		if _, err := rand.Read(octet); err != nil {
			return "", err
		}
		if octet[0] < 248 { // 248 = 4 × 62
			b.WriteByte(alphabet[int(octet[0])%len(alphabet)])
		}
	}
	return b.String(), nil
}
