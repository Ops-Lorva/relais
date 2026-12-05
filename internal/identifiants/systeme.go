package identifiants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// SecretsSysteme rend les valeurs de l'identifiant id pour une exécution
// lancée par le hub sans utilisateur (executions.LancerSysteme : opération
// préparée, relecture automatique) vers le boîtier boitierID, port
// console port ("" : aucun). L'identifiant doit être dans la portée du
// boîtier (son site, lui, ce port), ni retiré ni archivé (jamais un
// global) ; ErrRefuse sinon. Le contrôle de la connexion (déclarée sur le boîtier) reste à
// l'appelant. Journalise journal.credential_used, acteur « système »,
// avec motif (exécution, script), jamais une valeur.
func SecretsSysteme(ctx context.Context, d *app.Deps, boitierID int64, port string, id int64, motif string) (map[string]string, error) {
	return SecretsPour(ctx, d, nil, boitierID, port, id, motif)
}

// SecretsPour rend, comme SecretsSysteme, les valeurs de l'identifiant id
// choisi par le hub pour une exécution attribuée à u (relecture ou
// suppression demandée depuis une page : executions.LancerPour) ; le
// journal porte le nom de u (nil : « système »). Le droit de u sur le
// boîtier reste à l'appelant.
func SecretsPour(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, port string, id int64, motif string) (map[string]string, error) {
	var nom string
	err := d.DB.QueryRowContext(ctx, `SELECT i.nom FROM identifiants i, boitiers b WHERE `+dansLaPortee, id, boitierID, port, port).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRefuse
	}
	if err != nil {
		return nil, err
	}
	s, err := ouvrir(ctx, d, id)
	if err != nil {
		return nil, err
	}
	acteurID, acteur := (*int64)(nil), "système"
	if u != nil {
		acteurID, acteur = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, &boitierID, "journal.credential_used", nom+" · "+motif); err != nil {
		log.Printf("identifiants: journal : %v", err)
	}
	return s, nil
}

// dansLaPortee : l'identifiant i (?), en service, est dans la portée du
// boîtier b (?) en service, port console ? (deux fois ; "" : aucun).
const dansLaPortee = `i.id = ? AND b.id = ? AND i.retire_le IS NULL AND i.archive_le IS NULL AND b.revoque_le IS NULL AND (
	(i.portee = 'site' AND i.site_id = b.site_id) OR (i.portee = 'boitier' AND i.boitier_id = b.id)
	OR (i.portee = 'port' AND i.boitier_id = b.id AND ? != '' AND i.port_id = ?))`

// Apercu dit, d'un identifiant, son utilisateur et les secrets qu'il
// porte, sans les desceller.
type Apercu struct {
	Utilisateur     string
	Cle, MotDePasse bool
}

// ApercuPour rend l'aperçu de l'identifiant id dans la portée du boîtier
// (ErrRefuse sinon), comme SecretsPour : seul l'utilisateur est descellé,
// rien n'est journalisé. Le terminal SSH s'en sert pour se présenter à
// l'équipement, puis ne lit les secrets (SecretsPour) qu'après la clé
// d'hôte vérifiée.
func ApercuPour(ctx context.Context, d *app.Deps, boitierID int64, port string, id int64) (Apercu, error) {
	var user []byte
	var a Apercu
	err := d.DB.QueryRowContext(ctx, `SELECT i.utilisateur, IFNULL(length(i.cle_ssh), 0) > 0, IFNULL(length(i.mdp), 0) > 0
		FROM identifiants i, boitiers b WHERE `+dansLaPortee, id, boitierID, port, port).Scan(&user, &a.Cle, &a.MotDePasse)
	if errors.Is(err, sql.ErrNoRows) {
		return Apercu{}, ErrRefuse
	}
	if err != nil {
		return Apercu{}, err
	}
	if len(user) > 0 {
		clair, err := d.Cles.Ouvrir(user)
		if err != nil {
			return Apercu{}, fmt.Errorf("identifiants: %d, utilisateur illisible", id)
		}
		a.Utilisateur = string(clair)
	}
	return a, nil
}
