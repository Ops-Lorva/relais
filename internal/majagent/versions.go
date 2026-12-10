package majagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// Origins of a package (majs_agent.origine).
const (
	OrigineGitHub    = "github"
	OrigineTeleverse = "televerse"
)

// Archs are the architectures of the agent's packages (scripts/paquet.sh).
var Archs = []string{"amd64", "arm64", "armhf"}

// tailleMaxPaquet bounds the read of a .deb (Release or uploaded).
const tailleMaxPaquet = 128 << 20

// dossierPaquets, in RELAIS_DATA_DIR: packages encrypted at rest.
const dossierPaquets = "agent"

var (
	// motifVersion: the agent's version, like the agent-X.Y.Z tags.
	motifVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+~][0-9A-Za-z.+~-]{1,40})?$`)
	// motifNom: name of the Release's packages.
	motifNom = regexp.MustCompile(`^relais-agent_([^_/]+)_([a-z0-9]+)\.deb$`)
)

// Paquet is an agent package kept by the hub. CleID and Signature are
// those of its last signature, empty if it is not signed.
type Paquet struct {
	ID                    int64
	Version, Arch, SHA256 string
	Taille                int64
	Origine               string
	AjouteLe              int64
	CleID, Signature      string
	chemin                string
}

// Signe says whether the package has a signature.
func (p Paquet) Signe() bool { return p.Signature != "" }

// ChargeTexte returns the payload to sign with relais-sign, for the page.
func (p Paquet) ChargeTexte() string { return string(p.Charge()) }

// Charge returns the package's relais-agent-v1 payload.
func (p Paquet) Charge() []byte {
	h, _ := hex.DecodeString(p.SHA256)
	return signature.ChargeAgent(p.Version, p.Arch, h)
}

const requetePaquets = `SELECT m.id, m.version, m.arch, m.sha256, IFNULL(m.taille, 0), IFNULL(m.origine, ''), IFNULL(m.ajoute_le, 0),
	IFNULL(g.cle_id, ''), IFNULL(g.signature, ''), IFNULL(m.chemin, '')
	FROM majs_agent m LEFT JOIN signatures g ON g.type = 'agent' AND g.objet_id = m.id
	AND g.id = (SELECT MAX(id) FROM signatures WHERE type = 'agent' AND objet_id = m.id)`

func scannerPaquet(sc interface{ Scan(...any) error }) (Paquet, error) {
	var p Paquet
	err := sc.Scan(&p.ID, &p.Version, &p.Arch, &p.SHA256, &p.Taille, &p.Origine, &p.AjouteLe, &p.CleID, &p.Signature, &p.chemin)
	return p, err
}

// Paquets returns the kept packages, the most recent version first.
func Paquets(ctx context.Context, d *app.Deps) ([]Paquet, error) {
	rows, err := d.DB.QueryContext(ctx, requetePaquets+` ORDER BY m.ajoute_le DESC, m.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Paquet
	for rows.Next() {
		p, err := scannerPaquet(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(l, func(a, b Paquet) int {
		if c := comparerVersions(b.Version, a.Version); c != 0 {
			return c
		}
		return strings.Compare(a.Arch, b.Arch)
	})
	return l, nil
}

// lirePaquet returns package id, ErrIntrouvable otherwise.
func lirePaquet(ctx context.Context, d *app.Deps, id int64) (Paquet, error) {
	p, err := scannerPaquet(d.DB.QueryRowContext(ctx, requetePaquets+` WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Paquet{}, ErrIntrouvable
	}
	return p, err
}

// contenu rereads the package in clear.
func (p Paquet) contenu(d *app.Deps) ([]byte, error) {
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(p.chemin)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	clair, err := d.Cles.Lecteur(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(clair, tailleMaxPaquet+1))
}

// lireNom returns the version and the architecture of a Release package
// name (relais-agent_<version>_<arch>.deb).
func lireNom(nom string) (version, arch string, err error) {
	m := motifNom.FindStringSubmatch(nom)
	if m == nil || !motifVersion.MatchString(m[1]) || !slices.Contains(Archs, m[2]) {
		return "", "", ErrPaquet
	}
	return m[1], m[2], nil
}

// estDeb says whether b starts like a Debian package: ar archive whose
// first member is debian-binary.
func estDeb(b []byte) bool {
	const magie = "!<arch>\n"
	if len(b) < len(magie)+60 || string(b[:len(magie)]) != magie {
		return false
	}
	nom := strings.TrimRight(string(b[len(magie):len(magie)+16]), " /")
	return nom == "debian-binary"
}

// ajouterPaquet checks and keeps, encrypted, the deb package of version
// and arch. The same package already kept is returned as is; a different
// package of the same version and architecture is refused
// (ErrPaquetExiste).
func ajouterPaquet(ctx context.Context, d *app.Deps, u *app.Utilisateur, version, arch, origine string, deb []byte) (Paquet, error) {
	if !motifVersion.MatchString(version) || !slices.Contains(Archs, arch) || len(deb) > tailleMaxPaquet || !estDeb(deb) {
		return Paquet{}, ErrPaquet
	}
	h := sha256.Sum256(deb)
	somme := hex.EncodeToString(h[:])
	p, err := scannerPaquet(d.DB.QueryRowContext(ctx, requetePaquets+` WHERE m.version = ? AND m.arch = ?`, version, arch))
	switch {
	case err == nil && p.SHA256 == somme:
		return p, nil
	case err == nil:
		return Paquet{}, ErrPaquetExiste
	case !errors.Is(err, sql.ErrNoRows):
		return Paquet{}, err
	}
	chemin := dossierPaquets + "/relais-agent_" + version + "_" + arch + ".deb.rlv"
	if err := ecrireChiffre(d, chemin, deb); err != nil {
		return Paquet{}, err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO majs_agent (version, arch, sha256, taille, chemin, origine, ajoute_par, ajoute_le)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, version, arch, somme, len(deb), chemin, origine, u.ID, time.Now().Unix())
	if err != nil {
		return Paquet{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Paquet{}, err
	}
	return lirePaquet(ctx, d, id)
}

// ecrireChiffre writes b encrypted to chemin (relative to
// RELAIS_DATA_DIR), through a neighbouring file renamed once complete.
func ecrireChiffre(d *app.Deps, chemin string, b []byte) error {
	final := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(final), ".paquet-*")
	if err != nil {
		return err
	}
	w, err := d.Cles.Ecrivain(f)
	if err == nil {
		_, err = io.Copy(w, bytes.NewReader(b))
		if e := w.Close(); err == nil {
			err = e
		}
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), final)
}

// signerVersion signs each unsigned package of version with the active
// publishing key: by the hub (passphrase only for a key encrypted by
// passphrase), or by the pasted signatures, one per architecture
// (collees[arch], offline key). Nothing is kept if a signature is missing
// or wrong.
func signerVersion(ctx context.Context, d *app.Deps, u *app.Utilisateur, version, phrase string, collees map[string]string) error {
	ps, err := Paquets(ctx, d)
	if err != nil {
		return err
	}
	ps = slices.DeleteFunc(ps, func(p Paquet) bool { return p.Version != version || p.Signe() })
	if len(ps) == 0 {
		return ErrIntrouvable
	}
	type signe struct {
		p Paquet
		s publication.Signee
	}
	var l []signe
	for _, p := range ps {
		s, err := publication.SignerCharge(ctx, d, p.Charge(), phrase, collees[p.Arch])
		if err != nil {
			return err
		}
		l = append(l, signe{p, s})
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, x := range l {
		h := sha256.Sum256(x.p.Charge())
		if _, err := tx.ExecContext(ctx, `INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_par, signe_le, sha256, taille)
			VALUES ('agent', ?, ?, ?, ?, ?, ?, ?, ?, ?)`, x.p.ID, x.s.CleID, hex.EncodeToString(h[:]), x.s.Signature, x.s.HorsLigne,
			u.ID, time.Now().Unix(), x.p.SHA256, x.p.Taille); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	archs := make([]string, len(l))
	for i, x := range l {
		archs[i] = x.p.Arch
	}
	journaliser(ctx, d, u, nil, "majagent.audit.signed", version+" "+strings.Join(archs, ",")+" · "+l[0].s.CleID)
	return nil
}

// comparerVersions compares two X.Y.Z[-suffix] versions: -1, 0 or 1. A
// pre-release ("0.6.0-rc.1") precedes the version ("0.6.0").
func comparerVersions(a, b string) int {
	na, sa := decouper(a)
	nb, sb := decouper(b)
	for i := range na {
		if na[i] != nb[i] {
			if na[i] < nb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case sa == sb:
		return 0
	case sa == "":
		return 1
	case sb == "":
		return -1
	}
	return strings.Compare(sa, sb)
}

func decouper(v string) ([3]int, string) {
	var n [3]int
	suffixe := ""
	if i := strings.IndexAny(v, "-+~"); i >= 0 {
		v, suffixe = v[:i], v[i+1:]
	}
	for i, p := range strings.SplitN(v, ".", 3) {
		x := 0
		for _, c := range p {
			if c < '0' || c > '9' {
				break
			}
			x = x*10 + int(c-'0')
		}
		n[i] = x
	}
	return n, suffixe
}
