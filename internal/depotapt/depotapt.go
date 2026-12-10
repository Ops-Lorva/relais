// Package depotapt authenticates an agent package through the signed
// index of the Relais APT repository (scripts/depot-apt.sh): InRelease,
// clear-signed by the repository key, gives the hash of the
// architecture's Packages, which gives the package's. Nothing else to
// publish than the repository itself.
//
// The key frozen in the binary is that of deploy/apt/relais.asc
// (EMPREINTE_APT of deploy/install.sh); a self-hoster who publishes their
// own packages gives their repository and their key.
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

// CleOfficielle is the armoured public key of the official APT repository.
//
//go:embed relais.asc
var CleOfficielle []byte

// URLOfficielle is the official APT repository (RELAIS_INSTALL_APT of
// deploy/install.sh).
const URLOfficielle = "https://ops-lorva.github.io/relais/apt"

// Suite and component of the repository (scripts/depot-apt.sh).
const (
	suite     = "stable"
	composant = "main"
)

// Bounds of the indexes read.
const (
	tailleMaxRelease  = 1 << 20
	tailleMaxPackages = 32 << 20
)

var (
	// ErrIndex: InRelease not signed by a trusted key, or index inconsistent
	// with it.
	ErrIndex = errors.New("depotapt: index du dépôt APT refusé")
	// ErrAbsent: package, version or architecture absent from the signed
	// index.
	ErrAbsent = errors.New("depotapt: paquet absent du dépôt APT signé")
	// ErrEmpreinte: the package does not have the signed index's hash.
	ErrEmpreinte = errors.New("depotapt: paquet différent de l'index signé du dépôt APT")
)

// Lecteur returns at most max bytes of the given URL (GET, 200 only).
type Lecteur func(ctx context.Context, url string, max int64) ([]byte, error)

// Depot is an APT repository and the keys whose signature is accepted.
type Depot struct {
	URL  string
	Cles openpgp.EntityList
	Lire Lecteur
}

// Cles reads one or more armoured public keys.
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

// Entree is a package of the signed index.
type Entree struct {
	Fichier string // path in the repository, under pool/
	Taille  int64
	SHA256  string // hexadecimal, lowercase
}

// Verifier returns ErrEmpreinte if deb is not e's package.
func (e Entree) Verifier(deb []byte) error {
	h := sha256.Sum256(deb)
	if int64(len(deb)) != e.Taille || hex.EncodeToString(h[:]) != e.SHA256 {
		return fmt.Errorf("%w : %s", ErrEmpreinte, path.Base(e.Fichier))
	}
	return nil
}

// Paquet returns the signed index's entry for package nom, of the given
// version and architecture.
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
	// Only the signed text counts.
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

// paragraphes splits a Debian control file (Release, Packages):
// paragraphs separated by an empty line, "Name: value" fields,
// continuation lines starting with a space (joined by "\n").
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
