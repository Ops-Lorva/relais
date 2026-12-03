// Package sources lit les dépôts de scripts et de configurations déclarés
// sur le hub et les présente en lecture seule.
//
// Une source est un dépôt GitHub (public, ou privé par jeton) ou une
// archive tar.gz servie en HTTPS. Sa synchronisation n'écrase jamais rien :
// un élément nouveau ou changé ajoute une ligne, un élément absent est
// marqué disparu.
package sources

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/rangement"
)

// Source est un dépôt de scripts et de configurations déclaré sur le hub.
type Source struct {
	ID                                    int64
	Nom, Type, Depot, Ref, URL, EnteteNom string
	Officielle, Active                    bool
	Intervalle                            time.Duration
	Revision                              string
	SynchroLe                             int64
	Erreur                                string
	SecretDefini                          bool
}

// Element est un script ou un fichier lu dans une source.
type Element struct {
	ID, SourceID                  int64
	Source                        string // nom de la source
	Type                          string // "script" | "fichier"
	Chemin, Dossier, Nom, Version string
	Taille                        int64
	SHA512, MD5                   string
	Manifeste                     string
}

// Intervalles de synchronisation périodique.
const (
	IntervalleDefaut = 6 * time.Hour
	IntervalleMin    = 15 * time.Minute
)

// ErrSaisie est une saisie refusée ; Cle est la clé de traduction du
// message, à afficher tel quel.
type ErrSaisie struct{ Cle string }

func (e *ErrSaisie) Error() string { return e.Cle }

// ErrOfficielle signale une modification de la source officielle, qui se
// désactive mais ne se modifie pas.
var ErrOfficielle = &ErrSaisie{"sources.error.official"}

// ErrIntrouvable signale une source ou un élément inconnu.
var ErrIntrouvable = errors.New("source ou élément introuvable")

var (
	motifDepot  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	motifRef    = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_./-]*$`)
	motifEntete = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
)

// colonnes est la liste des colonnes lues par scanner.
const colonnes = `id, nom, type, IFNULL(depot, ''), ref, IFNULL(url, ''), IFNULL(entete_nom, ''), officielle, active,
	intervalle, IFNULL(revision, ''), IFNULL(synchro_le, 0), IFNULL(erreur, ''), secret IS NOT NULL AND length(secret) > 0`

func scanner(sc interface{ Scan(...any) error }) (Source, error) {
	var s Source
	var secondes int64
	err := sc.Scan(&s.ID, &s.Nom, &s.Type, &s.Depot, &s.Ref, &s.URL, &s.EnteteNom, &s.Officielle, &s.Active,
		&secondes, &s.Revision, &s.SynchroLe, &s.Erreur, &s.SecretDefini)
	s.Intervalle = time.Duration(secondes) * time.Second
	return s, err
}

// Lister rend toutes les sources, l'officielle d'abord, puis par nom.
func Lister(ctx context.Context, d *app.Deps) ([]Source, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT `+colonnes+` FROM sources ORDER BY officielle DESC, nom, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Source
	for rows.Next() {
		s, err := scanner(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, s)
	}
	return l, rows.Err()
}

// lireSource rend la source id et son secret déchiffré.
func lireSource(ctx context.Context, d *app.Deps, id int64) (Source, string, error) {
	s, err := scanner(d.DB.QueryRowContext(ctx, `SELECT `+colonnes+` FROM sources WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, "", ErrIntrouvable
	}
	if err != nil {
		return Source{}, "", err
	}
	var scelle []byte
	if err := d.DB.QueryRowContext(ctx, `SELECT secret FROM sources WHERE id = ?`, id).Scan(&scelle); err != nil {
		return Source{}, "", err
	}
	if len(scelle) == 0 {
		return s, "", nil
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return Source{}, "", fmt.Errorf("secret de la source illisible : %w", err)
	}
	return s, string(clair), nil
}

// valider normalise et contrôle une source saisie.
func valider(s *Source, secret string) error {
	s.Nom = strings.TrimSpace(s.Nom)
	s.Depot = strings.TrimSpace(s.Depot)
	s.Ref = strings.TrimSpace(s.Ref)
	s.URL = strings.TrimSpace(s.URL)
	s.EnteteNom = strings.TrimSpace(s.EnteteNom)
	if s.Nom == "" || len(s.Nom) > 100 {
		return &ErrSaisie{"sources.error.name"}
	}
	if s.Intervalle == 0 {
		s.Intervalle = IntervalleDefaut
	}
	if s.Intervalle < IntervalleMin {
		return &ErrSaisie{"sources.error.interval"}
	}
	switch s.Type {
	case "github":
		if !motifDepot.MatchString(s.Depot) {
			return &ErrSaisie{"sources.error.repository"}
		}
		if s.Ref == "" {
			s.Ref = "main"
		}
		if !motifRef.MatchString(s.Ref) || strings.Contains(s.Ref, "..") || len(s.Ref) > 200 {
			return &ErrSaisie{"sources.error.ref"}
		}
		s.URL, s.EnteteNom = "", ""
	case "archive":
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s.URL) > 2000 {
			return &ErrSaisie{"sources.error.url"}
		}
		if s.EnteteNom == "" && secret != "" {
			s.EnteteNom = "Authorization"
		}
		if s.EnteteNom != "" && !motifEntete.MatchString(s.EnteteNom) {
			return &ErrSaisie{"sources.error.header"}
		}
		s.Depot, s.Ref = "", "main"
	default:
		return &ErrSaisie{"sources.error.type"}
	}
	if strings.ContainsAny(secret, "\r\n\x00") || len(secret) > 4096 {
		return &ErrSaisie{"sources.error.secret"}
	}
	return nil
}

// sceller rend le secret scellé, nil s'il est vide.
func sceller(d *app.Deps, secret string) ([]byte, error) {
	if secret == "" {
		return nil, nil
	}
	return d.Cles.Sceller([]byte(secret))
}

func ecrireJournal(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, detail string) error {
	if u == nil {
		return journal.Ecrire(ctx, d.DB, nil, "système", nil, action, detail)
	}
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, detail)
}

// resume décrit une source au journal : nom et dépôt ou URL, sans secret.
func resume(s Source) string {
	if s.Type == "github" {
		return s.Nom + " · " + s.Depot + "@" + s.Ref
	}
	return s.Nom + " · " + sansRequete(s.URL)
}

// Ajouter déclare une source ; secret est le jeton GitHub ou la valeur de
// l'en-tête, scellé en base. Rend *ErrSaisie si la saisie est refusée.
func Ajouter(ctx context.Context, d *app.Deps, u *app.Utilisateur, s Source, secret string) (int64, error) {
	if err := valider(&s, secret); err != nil {
		return 0, err
	}
	scelle, err := sceller(d, secret)
	if err != nil {
		return 0, err
	}
	var par *int64
	if u != nil {
		par = &u.ID
	}
	res, err := d.DB.ExecContext(ctx,
		`INSERT INTO sources (nom, type, depot, ref, url, entete_nom, secret, intervalle, cree_par, cree_le)
		 VALUES (?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?)`,
		s.Nom, s.Type, s.Depot, s.Ref, s.URL, s.EnteteNom, scelle, int64(s.Intervalle/time.Second), par, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, ecrireJournal(ctx, d, u, "journal.source_added", resume(s))
}

// Modifier change une source ; un secret vide le laisse inchangé. La
// source officielle ne se modifie pas (ErrOfficielle).
func Modifier(ctx context.Context, d *app.Deps, u *app.Utilisateur, s Source, secret string) error {
	ancienne, _, err := lireSource(ctx, d, s.ID)
	if err != nil {
		return err
	}
	if ancienne.Officielle {
		return ErrOfficielle
	}
	s.Type = ancienne.Type
	if err := valider(&s, secret); err != nil {
		return err
	}
	if secret == "" && s.Type == "archive" && s.EnteteNom == "" && ancienne.SecretDefini {
		s.EnteteNom = ancienne.EnteteNom
	}
	scelle, err := sceller(d, secret)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx,
		`UPDATE sources SET nom = ?, depot = NULLIF(?, ''), ref = ?, url = NULLIF(?, ''), entete_nom = NULLIF(?, ''),
		 secret = COALESCE(?, secret), intervalle = ? WHERE id = ?`,
		s.Nom, s.Depot, s.Ref, s.URL, s.EnteteNom, scelle, int64(s.Intervalle/time.Second), s.ID); err != nil {
		return err
	}
	return ecrireJournal(ctx, d, u, "journal.source_changed", resume(s))
}

// Desactiver retire une source du catalogue ; ses éléments restent en base.
func Desactiver(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	return activer(ctx, d, u, id, false)
}

// Reactiver remet une source désactivée dans le catalogue.
func Reactiver(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	return activer(ctx, d, u, id, true)
}

func activer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, active bool) error {
	s, _, err := lireSource(ctx, d, id)
	if err != nil {
		return err
	}
	if s.Active == active {
		return nil
	}
	action := "journal.source_disabled"
	if active {
		action = "journal.source_enabled"
		_, err = d.DB.ExecContext(ctx, `UPDATE sources SET active = 1, desactivee_le = NULL WHERE id = ?`, id)
	} else {
		_, err = d.DB.ExecContext(ctx, `UPDATE sources SET active = 0, desactivee_le = ? WHERE id = ?`, time.Now().Unix(), id)
	}
	if err != nil {
		return err
	}
	return ecrireJournal(ctx, d, u, action, resume(s))
}

// Elements rend les éléments présents des sources actives, du type donné
// ("script", "fichier", "" pour les deux), triés par source puis dossier
// et nom.
func Elements(ctx context.Context, d *app.Deps, typ string) ([]Element, error) {
	rows, err := d.DB.QueryContext(ctx,
		`SELECT e.id, e.source_id, s.nom, e.type, e.chemin, IFNULL(e.nom, ''), IFNULL(e.version, ''), IFNULL(e.taille, 0),
		        IFNULL(e.sha512, ''), IFNULL(e.md5, ''), IFNULL(e.manifeste, '')
		 FROM source_elements e JOIN sources s ON s.id = e.source_id
		 WHERE s.active = 1 AND e.disparu_le IS NULL AND (? = '' OR e.type = ?)
		 ORDER BY s.officielle DESC, s.nom, s.id`, typ, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Element
	rang := map[int64]int{} // ordre des sources, donné par la requête
	for rows.Next() {
		var e Element
		if err := rows.Scan(&e.ID, &e.SourceID, &e.Source, &e.Type, &e.Chemin, &e.Nom, &e.Version, &e.Taille,
			&e.SHA512, &e.MD5, &e.Manifeste); err != nil {
			return nil, err
		}
		e.Dossier = dossierElement(e.Type, e.Chemin)
		if _, ok := rang[e.SourceID]; !ok {
			rang[e.SourceID] = len(rang)
		}
		l = append(l, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(l, func(a, b Element) int {
		return cmp.Or(cmp.Compare(rang[a.SourceID], rang[b.SourceID]), cmp.Compare(a.Dossier, b.Dossier),
			cmp.Compare(a.Nom, b.Nom), cmp.Compare(a.Chemin, b.Chemin))
	})
	return l, nil
}

// dossierElement rend le dossier d'affichage d'un élément d'après son
// chemin : celui d'un script est son dossier, celui d'un fichier le
// dossier de sa configuration.
func dossierElement(typ, chemin string) string {
	if typ == "fichier" {
		chemin = path.Dir(chemin)
	}
	return rangement.Dossier(chemin)
}

// lecteurChiffre déchiffre un fichier ouvert et le ferme avec lui.
type lecteurChiffre struct {
	io.Reader
	f *os.File
}

func (l lecteurChiffre) Close() error { return l.f.Close() }

// Ouvrir rend le contenu d'un élément, même disparu ou d'une source
// désactivée : l'archive zip d'un script (format d'import du jalon 1), le
// fichier en clair d'une configuration.
func Ouvrir(ctx context.Context, d *app.Deps, elementID int64) (io.ReadCloser, Element, error) {
	var e Element
	var donnees string
	err := d.DB.QueryRowContext(ctx,
		`SELECT e.id, e.source_id, s.nom, e.type, e.chemin, IFNULL(e.nom, ''), IFNULL(e.version, ''), IFNULL(e.taille, 0),
		        IFNULL(e.sha512, ''), IFNULL(e.md5, ''), IFNULL(e.manifeste, ''), IFNULL(e.donnees, '')
		 FROM source_elements e JOIN sources s ON s.id = e.source_id WHERE e.id = ?`, elementID).
		Scan(&e.ID, &e.SourceID, &e.Source, &e.Type, &e.Chemin, &e.Nom, &e.Version, &e.Taille, &e.SHA512, &e.MD5, &e.Manifeste, &donnees)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Element{}, ErrIntrouvable
	}
	if err != nil {
		return nil, Element{}, err
	}
	e.Dossier = dossierElement(e.Type, e.Chemin)
	if donnees == "" {
		return nil, Element{}, ErrIntrouvable
	}
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(donnees)))
	if err != nil {
		return nil, Element{}, err
	}
	r, err := d.Cles.Lecteur(f)
	if err != nil {
		f.Close()
		return nil, Element{}, err
	}
	return lecteurChiffre{r, f}, e, nil
}

// revisionVide est la révision notée pour un dépôt GitHub sans commit ;
// elle ne peut pas être un SHA.
const revisionVide = "vide"

// Vide dit si la dernière synchronisation a trouvé un dépôt GitHub sans
// commit.
func (s Source) Vide() bool { return s.Type == "github" && s.Revision == revisionVide }
