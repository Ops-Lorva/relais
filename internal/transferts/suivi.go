package transferts

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
)

// FonctionPlace est stockagedistant.Rentre vu de transferts, qui ne peut
// l'importer (stockagedistant → executions → transferts) : ok, ou manque
// octets et les chemins des fichiers inactifs dont la suppression
// suffirait ; lecture inconnue : ok faux, manque 0.
type FonctionPlace func(ctx context.Context, d *app.Deps, equipementID, taille int64) (ok bool, manque int64, aSupprimer []string, err error)

var (
	placesMu sync.Mutex
	places   = map[*app.Deps]FonctionPlace{}
)

// DefinirPlace pose la fonction de place pour d (stockagedistant.Register).
func DefinirPlace(d *app.Deps, f FonctionPlace) {
	placesMu.Lock()
	defer placesMu.Unlock()
	places[d] = f
}

// Place dit si un fichier rentre sur un équipement branché à un boîtier
// (« Envoyer vers », jalon 6).
type Place struct {
	BoitierID    int64
	Boitier      string
	EquipementID int64
	Equipement   string // nom, à défaut numéro de série
	Lue          bool   // stockage déjà lu
	Rentre       bool
	Manque       int64    // octets à libérer
	ASupprimer   []string // fichiers inactifs dont la suppression suffit
}

// Places rend, pour chaque boîtier visible de u et en ligne, chaque
// équipement lu (jamais un candidat) qui lui est rattaché ou branché sur
// l'un de ses ports console, et si le fichier y rentre ; par boîtier puis
// par équipement. Sans fonction de place posée : rien.
func Places(ctx context.Context, d *app.Deps, u *app.Utilisateur, fichierID int64) ([]Place, error) {
	placesMu.Lock()
	f := places[d]
	placesMu.Unlock()
	if f == nil || d.Agents == nil {
		return nil, nil
	}
	var taille int64
	err := d.DB.QueryRowContext(ctx, `SELECT taille FROM fichiers WHERE id = ?`, fichierID).Scan(&taille)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrIntrouvable
	}
	if err != nil {
		return nil, err
	}
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, e.id, COALESCE(NULLIF(e.nom, ''), e.serie) AS n FROM boitiers b
		JOIN equipements e ON e.candidat = 0 AND (e.boitier_id = b.id
			OR e.id IN (SELECT equipement_id FROM equipement_connexions WHERE type = 'console' AND boitier_id = b.id))
		WHERE b.revoque_le IS NULL AND `+filtre+`
		ORDER BY b.nom COLLATE NOCASE, b.id, n COLLATE NOCASE, e.id`, args...)
	if err != nil {
		return nil, err
	}
	var l []Place
	for rows.Next() {
		var p Place
		if err := rows.Scan(&p.BoitierID, &p.Boitier, &p.EquipementID, &p.Equipement); err != nil {
			rows.Close()
			return nil, err
		}
		if d.Agents.EnLigne(p.BoitierID) {
			l = append(l, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range l {
		p := &l[i]
		if p.Rentre, p.Manque, p.ASupprimer, err = f(ctx, d, p.EquipementID, taille); err != nil {
			return nil, err
		}
		p.Lue = p.Rentre || p.Manque > 0
	}
	return l, nil
}

// Presence est l'état d'un fichier sur un boîtier.
type Presence struct {
	BoitierID int64
	Boitier   string
	Etat      string // "en_cours" | "pret" | "erreur" | "expire"
	Jusqua    int64
	Erreur    string
}

// Etat rend, pour chaque boîtier visible de u où le fichier a été préparé,
// l'état de sa dernière préparation, par nom de boîtier.
func Etat(ctx context.Context, d *app.Deps, fichierID int64, u *app.Utilisateur) ([]Presence, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, t.jusqua, t.pret_le, t.erreur FROM transferts t
		JOIN boitiers b ON b.id = t.boitier_id
		WHERE t.id IN (SELECT MAX(id) FROM transferts WHERE fichier_id = ? AND annule_le IS NULL GROUP BY boitier_id)
		AND b.revoque_le IS NULL AND `+filtre+`
		ORDER BY b.nom COLLATE NOCASE`, append([]any{fichierID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	maintenant := time.Now().Unix()
	var l []Presence
	for rows.Next() {
		var p Presence
		var pret sql.NullInt64
		var erreur sql.NullString
		if err := rows.Scan(&p.BoitierID, &p.Boitier, &p.Jusqua, &pret, &erreur); err != nil {
			return nil, err
		}
		switch {
		case erreur.Valid:
			p.Etat, p.Erreur = "erreur", erreur.String
		case p.Jusqua <= maintenant:
			p.Etat = "expire"
		case pret.Valid:
			p.Etat = "pret"
		default:
			p.Etat = "en_cours"
		}
		l = append(l, p)
	}
	return l, rows.Err()
}
