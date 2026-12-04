package stockagedistant

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Stockage est un système de fichiers lu sur l'équipement (@stockage) ;
// Total ou Libre à -1 : non lu.
type Stockage struct {
	FS           string
	Total, Libre int64
}

// Lecture est la dernière lecture du stockage d'un équipement : systèmes
// de fichiers et fichiers de la dernière exécution qui les a lus, dans
// l'ordre du script. LuLe : heure de la lecture des systèmes de fichiers
// (0 : jamais lue).
type Lecture struct {
	Stockages []Stockage
	Fichiers  []Fichier
	LuLe      int64
}

// derniere rend l'exécution de la dernière lecture de la table pour
// l'équipement, et son heure ; "" si aucune.
func derniere(ctx context.Context, d *app.Deps, table string, equipementID int64) (string, int64, error) {
	var exec string
	var lu int64
	err := d.DB.QueryRowContext(ctx, `SELECT execution_id, lu_le FROM `+table+` WHERE equipement_id = ? AND execution_id IS NOT NULL
		ORDER BY lu_le DESC, rowid DESC LIMIT 1`, equipementID).Scan(&exec, &lu)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return exec, lu, err
}

// Lire rend la dernière lecture du stockage de l'équipement. Un système
// de fichiers ou un fichier lu deux fois dans la même exécution garde sa
// dernière ligne.
func Lire(ctx context.Context, d *app.Deps, equipementID int64) (Lecture, error) {
	var l Lecture
	exec, lu, err := derniere(ctx, d, "stockages", equipementID)
	if err != nil || exec == "" {
		return l, err
	}
	l.LuLe = lu
	rows, err := d.DB.QueryContext(ctx, `SELECT fs, IFNULL(total, -1), IFNULL(libre, -1) FROM stockages
		WHERE equipement_id = ? AND execution_id = ? ORDER BY rowid`, equipementID, exec)
	if err != nil {
		return l, err
	}
	defer rows.Close()
	for rows.Next() {
		var s Stockage
		if err := rows.Scan(&s.FS, &s.Total, &s.Libre); err != nil {
			return l, err
		}
		l.Stockages = slices.DeleteFunc(l.Stockages, func(x Stockage) bool { return x.FS == s.FS })
		l.Stockages = append(l.Stockages, s)
	}
	if err := rows.Err(); err != nil {
		return l, err
	}
	if exec, _, err = derniere(ctx, d, "equipement_fichiers", equipementID); err != nil || exec == "" {
		return l, err
	}
	rows, err = d.DB.QueryContext(ctx, `SELECT fs, nom, IFNULL(taille, -1), etat FROM equipement_fichiers
		WHERE equipement_id = ? AND execution_id = ? ORDER BY rowid`, equipementID, exec)
	if err != nil {
		return l, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Fichier
		if err := rows.Scan(&f.FS, &f.Nom, &f.Taille, &f.Etat); err != nil {
			return l, err
		}
		l.Fichiers = slices.DeleteFunc(l.Fichiers, func(x Fichier) bool { return x.FS == f.FS && x.Nom == f.Nom })
		l.Fichiers = append(l.Fichiers, f)
	}
	return l, rows.Err()
}

// supprimable dit si le fichier peut être proposé à la suppression :
// inactif, de taille lue, et de nom passable au script (sans blanc).
func supprimable(f Fichier) bool {
	return f.Etat == EtatInactif && f.Taille >= 0 && !strings.ContainsAny(f.Chemin(), " \t")
}

// Rentre dit si un fichier de taille octets rentre sur l'équipement
// (dernière lecture), dans le système de fichiers le plus libre ; sinon,
// manque octets à libérer, et les fichiers inactifs dont la suppression
// suffirait, les plus gros d'abord (aSupprimer, vide si même eux ne
// suffisent pas). Jamais un fichier en service ni « autre ». Lecture
// inconnue : ok faux, manque 0.
func Rentre(ctx context.Context, d *app.Deps, equipementID, taille int64) (ok bool, manque int64, aSupprimer []Fichier, err error) {
	l, err := Lire(ctx, d, equipementID)
	if err != nil {
		return false, 0, nil, err
	}
	fs := slices.DeleteFunc(slices.Clone(l.Stockages), func(s Stockage) bool { return s.Libre < 0 })
	if len(fs) == 0 {
		return false, 0, nil, nil
	}
	slices.SortStableFunc(fs, func(a, b Stockage) int { return cmp.Compare(b.Libre, a.Libre) })
	if fs[0].Libre >= taille {
		return true, 0, nil, nil
	}
	for _, s := range fs {
		var inactifs []Fichier
		for _, f := range l.Fichiers {
			if strings.TrimSuffix(f.FS, ":") == strings.TrimSuffix(s.FS, ":") && supprimable(f) {
				inactifs = append(inactifs, f)
			}
		}
		slices.SortStableFunc(inactifs, func(a, b Fichier) int { return cmp.Compare(b.Taille, a.Taille) })
		libre := s.Libre
		var choisis []Fichier
		for _, f := range inactifs {
			if libre >= taille {
				break
			}
			libre += f.Taille
			choisis = append(choisis, f)
		}
		if libre >= taille {
			return false, taille - s.Libre, choisis, nil
		}
	}
	return false, taille - fs[0].Libre, nil, nil
}
