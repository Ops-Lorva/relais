// Package depotapt authentifie un paquet de l'agent par l'index signé du
// dépôt APT de Relais (scripts/depot-apt.sh) : InRelease, signé en clair
// par la clé du dépôt, donne l'empreinte de Packages de l'architecture,
// qui donne celle du paquet. Rien d'autre à publier que le dépôt lui-même.
//
// La clé figée dans le binaire est celle de deploy/apt/relais.asc
// (EMPREINTE_APT de deploy/install.sh) ; un auto-hébergeur qui publie ses
// propres paquets donne son dépôt et sa clé.
package depotapt

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
)

// CleOfficielle est la clé publique du dépôt APT officiel, armurée.
//
//go:embed relais.asc
var CleOfficielle []byte

// URLOfficielle est le dépôt APT officiel (RELAIS_INSTALL_APT de
// deploy/install.sh).
const URLOfficielle = "https://ops-lorva.github.io/relais/apt"

// Suite et composant du dépôt (scripts/depot-apt.sh).
const (
	suite     = "stable"
	composant = "main"
)

// Bornes des index lus.
const (
	tailleMaxRelease  = 1 << 20
	tailleMaxPackages = 32 << 20
)

var (
	// ErrIndex : InRelease non signé par une clé de confiance, ou index
	// incohérent avec lui.
	ErrIndex = errors.New("depotapt: index du dépôt APT refusé")
	// ErrAbsent : paquet, version ou architecture absents de l'index signé.
	ErrAbsent = errors.New("depotapt: paquet absent du dépôt APT signé")
	// ErrEmpreinte : le paquet n'a pas l'empreinte de l'index signé.
	ErrEmpreinte = errors.New("depotapt: paquet différent de l'index signé du dépôt APT")
)

// Lecteur rend au plus max octets de l'URL donnée (GET, 200 seulement).
type Lecteur func(ctx context.Context, url string, max int64) ([]byte, error)

// Depot est un dépôt APT et les clés dont on accepte la signature.
type Depot struct {
	URL  string
	Cles openpgp.EntityList
	Lire Lecteur
}

// Cles lit une ou plusieurs clés publiques armurées.
func Cles(armure []byte) (openpgp.EntityList, error) {
	l, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armure))
	if err != nil {
		return nil, fmt.Errorf("clé du dépôt APT illisible : %w", err)
	}
	if len(l) == 0 {
		return nil, errors.New("clé du dépôt APT absente")
	}
	return l, nil
}

// Entree est un paquet de l'index signé.
type Entree struct {
	Fichier string // chemin dans le dépôt, sous pool/
	Taille  int64
	SHA256  string // hexadécimal, minuscules
}

// Verifier rend ErrEmpreinte si deb n'est pas le paquet de e.
func (e Entree) Verifier(deb []byte) error {
	h := sha256.Sum256(deb)
	if int64(len(deb)) != e.Taille || hex.EncodeToString(h[:]) != e.SHA256 {
		return fmt.Errorf("%w : %s", ErrEmpreinte, path.Base(e.Fichier))
	}
	return nil
}

// Paquet rend l'entrée de l'index signé pour le paquet nom, de version et
// d'architecture données.
func (d Depot) Paquet(ctx context.Context, nom, version, arch string) (Entree, error) {
	base := strings.TrimRight(d.URL, "/")
	brut, err := d.Lire(ctx, base+"/dists/"+suite+"/InRelease", tailleMaxRelease)
	if err != nil {
		return Entree{}, err
	}
	bloc, _ := clearsign.Decode(brut)
	if bloc == nil {
		return Entree{}, fmt.Errorf("%w : InRelease non signé", ErrIndex)
	}
	if _, err := bloc.VerifySignature(d.Cles, nil); err != nil {
		return Entree{}, fmt.Errorf("%w : signature de InRelease : %v", ErrIndex, err)
	}
	// Seul le texte signé compte.
	release := paragraphes(bloc.Plaintext)
	if len(release) == 0 {
		return Entree{}, fmt.Errorf("%w : InRelease vide", ErrIndex)
	}
	index := composant + "/binary-" + arch + "/Packages"
	sommeIndex, tailleIndex := "", int64(-1)
	for _, l := range strings.Split(release[0]["SHA256"], "\n") {
		if c := strings.Fields(l); len(c) == 3 && c[2] == index {
			sommeIndex = strings.ToLower(c[0])
			tailleIndex, _ = strconv.ParseInt(c[1], 10, 64)
		}
	}
	if sommeIndex == "" {
		return Entree{}, fmt.Errorf("%w : %s", ErrAbsent, index)
	}
	packages, err := d.Lire(ctx, base+"/dists/"+suite+"/"+index, tailleMaxPackages)
	if err != nil {
		return Entree{}, err
	}
	h := sha256.Sum256(packages)
	if int64(len(packages)) != tailleIndex || hex.EncodeToString(h[:]) != sommeIndex {
		return Entree{}, fmt.Errorf("%w : %s différent de InRelease", ErrIndex, index)
	}
	for _, p := range paragraphes(packages) {
		if p["Package"] != nom || p["Version"] != version || p["Architecture"] != arch {
			continue
		}
		e := Entree{Fichier: p["Filename"], SHA256: strings.ToLower(p["SHA256"])}
		e.Taille, err = strconv.ParseInt(p["Size"], 10, 64)
		if err != nil || e.Taille <= 0 || len(e.SHA256) != 64 ||
			!strings.HasPrefix(e.Fichier, "pool/") || path.Clean(e.Fichier) != e.Fichier {
			return Entree{}, fmt.Errorf("%w : entrée %s %s %s illisible", ErrIndex, nom, version, arch)
		}
		return e, nil
	}
	return Entree{}, fmt.Errorf("%w : %s %s %s", ErrAbsent, nom, version, arch)
}

// paragraphes découpe un fichier de contrôle Debian (Release, Packages) :
// paragraphes séparés par une ligne vide, champs « Nom: valeur », lignes
// de suite commençant par une espace (jointes par « \n »).
func paragraphes(b []byte) []map[string]string {
	var l []map[string]string
	var p map[string]string
	dernier := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		ligne := strings.TrimRight(sc.Text(), "\r")
		switch {
		case strings.TrimSpace(ligne) == "":
			p, dernier = nil, ""
		case ligne[0] == ' ' || ligne[0] == '\t':
			if p != nil && dernier != "" {
				p[dernier] += "\n" + strings.TrimSpace(ligne)
			}
		default:
			nom, valeur, ok := strings.Cut(ligne, ":")
			if !ok {
				continue
			}
			if p == nil {
				p = map[string]string{}
				l = append(l, p)
			}
			dernier = nom
			p[nom] = strings.TrimSpace(valeur)
		}
	}
	return l
}
