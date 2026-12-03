package sources

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Dossiers des sources sous RELAIS_DATA_DIR.
const (
	dossierSources  = "sources"
	dossierTravail  = "sources/travail"  // extractions en cours
	dossierExtraits = "sources/extraits" // extractions terminées, gardées
)

// maxLignesErreur borne le nombre d'éléments refusés listés dans l'erreur
// d'une source.
const maxLignesErreur = 20

// present est un élément présent en base pour une source.
type present struct {
	id                int64
	sha512, manifeste string
}

// bilan compte les changements d'une synchronisation.
type bilan struct{ ajoutes, changes, disparus int }

// enregistrer applique la lecture d'une révision à la source : éléments
// nouveaux ou changés ajoutés (données chiffrées sous
// <Donnees>/sources/<id>/), éléments changés ou absents marqués disparus,
// révision et erreur de la source mises à jour. Rien n'est écrasé.
func enregistrer(ctx context.Context, d *app.Deps, s Source, revision string, lus []lu, refus []error) (b bilan, err error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return b, err
	}
	defer tx.Rollback()

	presents := map[string]present{}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, chemin, IFNULL(sha512, ''), IFNULL(manifeste, '') FROM source_elements WHERE source_id = ? AND disparu_le IS NULL`, s.ID)
	if err != nil {
		return b, err
	}
	for rows.Next() {
		var p present
		var chemin string
		if err := rows.Scan(&p.id, &chemin, &p.sha512, &p.manifeste); err != nil {
			rows.Close()
			return b, err
		}
		presents[chemin] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return b, err
	}

	maintenant := time.Now().Unix()
	vus := map[string]bool{}
	for i := range lus {
		l := &lus[i]
		vus[l.Chemin] = true
		p, existe := presents[l.Chemin]
		if existe && p.sha512 == l.SHA512 && p.manifeste == l.Manifeste {
			if _, err := tx.ExecContext(ctx, `UPDATE source_elements SET vu_le = ? WHERE id = ?`, maintenant, p.id); err != nil {
				return b, err
			}
			continue
		}
		if existe {
			b.changes++
			if _, err := tx.ExecContext(ctx, `UPDATE source_elements SET disparu_le = ? WHERE id = ?`, maintenant, p.id); err != nil {
				return b, err
			}
		} else {
			b.ajoutes++
		}
		if err := ajouter(ctx, tx, d, s.ID, revision, maintenant, l); err != nil {
			return b, err
		}
	}
	for chemin, p := range presents {
		if vus[chemin] {
			continue
		}
		b.disparus++
		if _, err := tx.ExecContext(ctx, `UPDATE source_elements SET disparu_le = ? WHERE id = ?`, maintenant, p.id); err != nil {
			return b, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sources SET revision = ?, synchro_le = ?, erreur = NULLIF(?, '') WHERE id = ?`,
		revision, maintenant, texteRefus(refus), s.ID); err != nil {
		return b, err
	}
	return b, tx.Commit()
}

// ajouter insère la ligne d'un élément et écrit ses données chiffrées.
func ajouter(ctx context.Context, tx *sql.Tx, d *app.Deps, source int64, revision string, maintenant int64, l *lu) error {
	res, err := tx.ExecContext(ctx,
		`INSERT INTO source_elements (source_id, type, chemin, nom, version, manifeste, taille, sha512, md5, revision, vu_le)
		 VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?)`,
		source, l.Type, l.Chemin, l.Nom, l.Version, l.Manifeste, l.Taille, l.SHA512, l.MD5, revision, maintenant)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	chemin := filepath.ToSlash(filepath.Join(dossierSources, strconv.FormatInt(source, 10), strconv.FormatInt(id, 10)+".rlv"))
	if _, err := tx.ExecContext(ctx, `UPDATE source_elements SET donnees = ? WHERE id = ?`, chemin, id); err != nil {
		return err
	}
	src, err := l.contenu()
	if err != nil {
		return err
	}
	defer src.Close()
	return ecrireChiffre(d, chemin, src)
}

// ecrireChiffre chiffre src dans <Donnees>/chemin, par un fichier
// temporaire du même dossier renommé à la fin. Un fichier déjà présent
// n'est pas remplacé.
func ecrireChiffre(d *app.Deps, chemin string, src io.Reader) error {
	final := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if _, err := os.Lstat(final); err == nil {
		return fmt.Errorf("%s existe déjà", chemin)
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(final), ".source-*")
	if err != nil {
		return err
	}
	defer tmp.Close()
	w, err := d.Cles.Ecrivain(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, src); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), final)
}

// texteRefus met les éléments refusés en texte, une ligne chacun, au plus
// maxLignesErreur.
func texteRefus(refus []error) string {
	var l []string
	for i, e := range refus {
		if i == maxLignesErreur {
			l = append(l, fmt.Sprintf("… (+%d)", len(refus)-maxLignesErreur))
			break
		}
		l = append(l, e.Error())
	}
	return strings.Join(l, "\n")
}

// dossierExtraction crée le dossier de travail d'une extraction.
func dossierExtraction(d *app.Deps, source int64) (string, error) {
	parent := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossierTravail))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, strconv.FormatInt(source, 10)+"-*")
}

// ranger déplace un dossier d'extraction terminé vers
// <Donnees>/sources/extraits/<source>/<date>-<révision> : il n'est jamais
// supprimé par le hub.
func ranger(d *app.Deps, source int64, travail, revision string) error {
	parent := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossierExtraits), strconv.FormatInt(source, 10))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	nom := time.Now().UTC().Format("20060102-150405.000000000")
	if r := nomSur(revision); r != "" {
		nom += "-" + r
	}
	return os.Rename(travail, filepath.Join(parent, nom))
}

// nomSur garde d'une révision les caractères sûrs dans un nom de fichier,
// au plus 12.
func nomSur(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
			if b.Len() == 12 {
				break
			}
		}
	}
	return b.String()
}
