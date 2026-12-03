package utilisateurs

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// lignesJournal est le nombre de lignes par page du journal.
const lignesJournal = 200

type evenement struct {
	ID             int64
	Quand          int64
	Acteur         string
	Boitier        sql.NullString
	Action, Detail string
}

type choix struct {
	ID     int64
	Nom    string
	Choisi bool
}

type vueJournal struct {
	Lignes    []evenement
	Boitiers  []choix
	Personnes []choix
	Boitier   int64 // filtres en cours, 0 = tous
	Personne  int64
	Suite     int64 // ?avant= de la page suivante, 0 s'il n'y en a pas
}

// pageJournal affiche le journal, du plus récent au plus ancien, filtré
// par boîtier et par personne ; ?avant=<id> donne la page suivante.
func pageJournal(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	q := r.URL.Query()
	entier := func(cle string) int64 {
		n, _ := strconv.ParseInt(q.Get(cle), 10, 64)
		return max(n, 0)
	}
	v := vueJournal{Boitier: entier("boitier"), Personne: entier("personne")}
	avant := entier("avant")

	requete := `SELECT j.id, j.quand, j.acteur, b.nom, j.action, IFNULL(j.detail, '')
		FROM journal j LEFT JOIN boitiers b ON b.id = j.boitier_id WHERE 1=1`
	var args []any
	if v.Boitier != 0 {
		requete += ` AND j.boitier_id = ?`
		args = append(args, v.Boitier)
	}
	if v.Personne != 0 {
		requete += ` AND j.acteur_id = ?`
		args = append(args, v.Personne)
	}
	if avant != 0 {
		requete += ` AND j.id < ?`
		args = append(args, avant)
	}
	requete += ` ORDER BY j.id DESC LIMIT ?`
	args = append(args, lignesJournal+1)

	err := func() error {
		rows, err := d.DB.QueryContext(ctx, requete, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e evenement
			if err := rows.Scan(&e.ID, &e.Quand, &e.Acteur, &e.Boitier, &e.Action, &e.Detail); err != nil {
				return err
			}
			v.Lignes = append(v.Lignes, e)
		}
		return rows.Err()
	}()
	if err == nil {
		v.Boitiers, err = choixDe(ctx, d, `SELECT id, nom FROM boitiers ORDER BY nom COLLATE NOCASE`, v.Boitier)
	}
	if err == nil {
		v.Personnes, err = choixDe(ctx, d, `SELECT id, nom FROM utilisateurs ORDER BY nom COLLATE NOCASE`, v.Personne)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if len(v.Lignes) > lignesJournal {
		v.Lignes = v.Lignes[:lignesJournal]
		v.Suite = v.Lignes[lignesJournal-1].ID
	}
	ui.Afficher(w, r, gabarits, "journal", ui.Page{Titre: "Journal", Nav: "journal", Donnees: v})
}

func choixDe(ctx context.Context, d *app.Deps, requete string, choisi int64) ([]choix, error) {
	rows, err := d.DB.QueryContext(ctx, requete)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []choix
	for rows.Next() {
		var c choix
		if err := rows.Scan(&c.ID, &c.Nom); err != nil {
			return nil, err
		}
		c.Choisi = c.ID == choisi
		l = append(l, c)
	}
	return l, rows.Err()
}
