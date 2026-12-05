package stockagedistant

import (
	"context"
	"database/sql"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// tailleMax borne une taille lue (comme lignes.Analyser).
const tailleMax = 1 << 50

// Ingerer range les lignes @stockage et @fichier de l'exécution execID,
// lues sur l'équipement (résolu par equipements.Ingerer) ; les autres
// types sont ignorés. Les parties d'une même exécution s'ajoutent à la
// même lecture. Les lignes viennent du boîtier : revalidées ici, une ligne
// incomplète ou hors bornes est ignorée et comptée.
func Ingerer(ctx context.Context, d *app.Deps, equipementID int64, execID string, l []lignes.Ligne) error {
	maintenant := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ignorees := 0
	for _, x := range l {
		c := x.Champs
		switch x.Type {
		case lignes.TypeStockage:
			total, ok1 := taille(c["total"])
			libre, ok2 := taille(c["libre"])
			if c["fs"] == "" || !ok1 || !ok2 {
				ignorees++
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO stockages (equipement_id, fs, total, libre, lu_le, execution_id) VALUES (?, ?, ?, ?, ?, ?)`,
				equipementID, c["fs"], total, libre, maintenant, execID); err != nil {
				return err
			}
		case lignes.TypeFichier:
			t, ok := taille(c["taille"])
			etat := c["etat"]
			if etat == "" {
				etat = EtatAutre
			}
			if c["fs"] == "" || c["nom"] == "" || !ok || !slices.Contains(lignes.Etats, etat) {
				ignorees++
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO equipement_fichiers (equipement_id, fs, nom, taille, etat, lu_le, execution_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				equipementID, c["fs"], c["nom"], t, etat, maintenant, execID); err != nil {
				return err
			}
		}
	}
	if ignorees > 0 {
		log.Printf("stockagedistant: %s : %d ligne(s) ignorée(s)", execID, ignorees)
	}
	return tx.Commit()
}

// taille lit une taille en octets ; vide : inconnue (NULL).
func taille(s string) (sql.NullInt64, bool) {
	if s == "" {
		return sql.NullInt64{}, true
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || n > tailleMax {
		return sql.NullInt64{}, false
	}
	return sql.NullInt64{Int64: n, Valid: true}, true
}
