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

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// AliasHub est le nom du bloc du hub dans le fichier de config SSH : les
// blocs des boîtiers y rebondissent (ProxyJump).
const AliasHub = "relais-hub"

// aliasCle est le HostKeyAlias du hub. Le fichier sert aussi de
// known_hosts (UserKnownHostsFile) : sa dernière ligne, « host <clé> »,
// est un bloc Host sans effet pour ssh_config et, pour known_hosts, la
// clé de l'hôte « host ». Les autres lignes ne sont pas des clés : ssh
// les ignore en lisant les clés connues.
const aliasCle = "host"

// ErrSansRebond : rebond coupé, ou adresse publiée inconnue.
var ErrSansRebond = errors.New("bastion: rebond SSH sans adresse publiée")

// ConfigSSH écrit le fichier ssh_config de u : le bloc du hub, au nom de
// login, puis un bloc par boîtier non révoqué que u voit, dans la langue
// langue. fichier est le chemin où le poste l'enregistre, relu comme
// known_hosts pour vérifier la clé du hub sans question. Un nom de
// boîtier qui casserait la syntaxe est nettoyé et le boîtier joint par
// son adresse de tunnel ; sans adresse, ou en double, il est écarté.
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

	// Toute valeur écrite passe par valeurSure, en dernier rempart : une
	// valeur hors format fait refuser le fichier entier.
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
	// cheminSur : chemin du fichier sur le poste, sans blanc ni guillemet.
	cheminSur = regexp.MustCompile(`^[A-Za-z0-9~/._-]+$`)
	// valeurSure : valeur d'une option (le « : » pour une IPv6).
	valeurSure = regexp.MustCompile(`^[A-Za-z0-9~/._:-]+$`)
	// aliasSur : motif d'un bloc Host, sans joker ni négation.
	aliasSur = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
)

type boitierVu struct{ nom, ip string }

// boitiersVisibles rend les boîtiers non révoqués que u voit, par nom.
func boitiersVisibles(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]boitierVu, error) {
	filtre, args := auth.FiltreBoitiers(u, "")
	rows, err := d.DB.QueryContext(ctx, `SELECT nom, IFNULL(ip_tunnel, '') FROM boitiers WHERE revoque_le IS NULL AND `+filtre+`
		ORDER BY nom COLLATE NOCASE, id`, args...)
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

// nettoyerNom garde d'un nom les lettres et chiffres ASCII, points,
// tirets et soulignés ; toute autre suite de caractères (espace, retour
// à la ligne, *, ?, !, guillemet…) devient un tiret, et les tirets et
// points en tête ou en fin tombent.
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

// portSiPasVingtDeux rend port, ou "" pour 22.
func portSiPasVingtDeux(port string) string {
	if port == "22" {
		return ""
	}
	return port
}
