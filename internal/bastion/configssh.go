package bastion

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// AliasHub is the name of the hub's block in the SSH config file: the
// boxes' blocks jump through it (ProxyJump).
const AliasHub = "relais-hub"

// aliasCle is the hub's HostKeyAlias. The file also serves as
// known_hosts (UserKnownHostsFile): its last line, "host <key>", is a
// Host block with no effect for ssh_config and, for known_hosts, the key
// of host "host". The other lines are not keys: ssh ignores them when
// reading the known keys.
const aliasCle = "host"

// ErrSansRebond: jump off, or published address unknown.
var ErrSansRebond = errors.New("bastion: rebond SSH sans adresse publiée")

// ConfigSSH writes u's ssh_config file: the hub's block, in the name of
// login, then one block per non-revoked box that u sees, in language
// langue. fichier is the path where the workstation saves it, reread as
// known_hosts to check the hub's key without a question. A box name that
// would break the syntax is cleaned and the box reached by its tunnel
// address; without an address, or duplicated, it is left out.
func ConfigSSH(ctx context.Context, d *app.Deps, u *app.Utilisateur, login, fichier, langue string) ([]byte, error) {
	p, err := LirePublication(ctx, d)
	if err != nil {
		return nil, err
	}
	if p.Coupe || !HoteSur(p.Hote) || !portValide(p.PortPublie) {
		return nil, ErrSansRebond
	}
	if !HoteSur(login) || strings.Contains(login, ":") {
		return nil, errors.New("bastion: identifiant hors format")
	}
	if !cheminSur.MatchString(fichier) {
		return nil, errors.New("bastion: chemin du fichier hors format")
	}
	pub, err := CleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	cle := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	connue := p.Hote + " " + cle
	if p.PortPublie != "22" {
		connue = "[" + p.Hote + "]:" + p.PortPublie + " " + cle
	}

	// Every value written goes through valeurSure, as a last line of
	// defence: a value outside the format makes the whole file refused.
	var b bytes.Buffer
	var horsFormat error
	ligne := func(s ...string) { b.WriteString(strings.Join(s, "") + "\n") }
	option := func(nom, valeur string) {
		if !valeurSure.MatchString(valeur) {
			horsFormat = fmt.Errorf("bastion: %s hors format", nom)
		}
		ligne("    ", nom, " ", valeur)
	}
	ligne("# ", i18n.T(langue, "bastion.config.entete", joindre(p.Hote, portSiPasVingtDeux(p.PortPublie)), login))
	ligne("# ", i18n.T(langue, "bastion.config.regenere"))
	ligne("# ", i18n.T(langue, "bastion.config.cle", ssh.FingerprintSHA256(pub)))
	ligne("# ", connue)
	ligne()
	ligne("Host ", AliasHub)
	option("HostName", p.Hote)
	if p.PortPublie != "22" {
		option("Port", p.PortPublie)
	}
	option("User", login)
	option("HostKeyAlias", aliasCle)
	option("UserKnownHostsFile", fichier)
	option("StrictHostKeyChecking", "yes")
	option("UpdateHostKeys", "no")

	boitiers, err := boitiersVisibles(ctx, d, u)
	if err != nil {
		return nil, err
	}
	pris := map[string]bool{AliasHub: true}
	for _, bt := range boitiers {
		alias, cible := nettoyerNom(bt.nom), bt.nom
		if alias != bt.nom {
			ip, err := netip.ParseAddr(bt.ip)
			if err != nil || !HoteSur(ip.String()) {
				continue
			}
			cible = ip.String()
		}
		if alias == "" || !aliasSur.MatchString(alias) || pris[strings.ToLower(alias)] {
			continue
		}
		pris[strings.ToLower(alias)] = true
		ligne()
		ligne("Host ", alias)
		option("HostName", cible)
		option("User", "tech")
		option("ProxyJump", AliasHub)
	}
	ligne()
	ligne("# ", i18n.T(langue, "bastion.config.cle_hub"))
	ligne(aliasCle, " ", cle)
	if horsFormat != nil {
		return nil, horsFormat
	}
	return b.Bytes(), nil
}

var (
	// cheminSur: path of the file on the workstation, without blanks or
	// quotes.
	cheminSur = regexp.MustCompile(`^[A-Za-z0-9~/._-]+$`)
	// valeurSure: value of an option (the ":" for an IPv6).
	valeurSure = regexp.MustCompile(`^[A-Za-z0-9~/._:-]+$`)
	// aliasSur: pattern of a Host block, without wildcard or negation.
	aliasSur = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
)

type boitierVu struct{ nom, ip string }

// boitiersVisibles returns the non-revoked boxes u sees, by name; not
// the lite boxes, which the jump host refuses.
func boitiersVisibles(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]boitierVu, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	rows, err := d.DB.QueryContext(ctx, `SELECT nom, IFNULL(ip_tunnel, '') FROM boitiers WHERE revoque_le IS NULL AND mode != ? AND `+filtre+`
		ORDER BY nom COLLATE NOCASE, id`, append([]any{agentproto.ModeLite}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var r []boitierVu
	for rows.Next() {
		var b boitierVu
		if err := rows.Scan(&b.nom, &b.ip); err != nil {
			return nil, err
		}
		r = append(r, b)
	}
	return r, rows.Err()
}

// nettoyerNom keeps from a name the ASCII letters and digits, dots,
// hyphens and underscores; any other run of characters (space, line
// break, *, ?, !, quote…) becomes a hyphen, and leading or trailing
// hyphens and dots fall away.
func nettoyerNom(nom string) string {
	var b strings.Builder
	for _, c := range nom {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-':
			b.WriteRune(c)
		case !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-.")
}

// portSiPasVingtDeux returns port, or "" for 22.
func portSiPasVingtDeux(port string) string {
	if port == "22" {
		return ""
	}
	return port
}
