package equipements

import (
	"context"
	"database/sql"
	"strings"
)

// voisin est un équipement vu en CDP ou LLDP, par un boîtier (état du
// boîtier, jalon 3) ou par un équipement (@voisin).
type voisin struct {
	Nom, Modele, Adresse, Protocole string
}

// candidatVoisin fait d'un voisin à adresse joignable un candidat « à
// identifier » du site (source cdp ou lldp) ; la plateforme annoncée va
// dans fabricant. Jamais une connexion déclarée.
func candidatVoisin(ctx context.Context, tx *sql.Tx, siteID sql.NullInt64, boitierID int64, v voisin, quand int64) error {
	a, ok := adresse(v.Adresse)
	if !ok {
		return nil
	}
	source := "cdp"
	if strings.Contains(strings.ToLower(v.Protocole), "lldp") {
		source = "lldp"
	}
	return noterCandidat(ctx, tx, candidat{SiteID: siteID, BoitierID: boitierID, Adresse: a, Nom: tronquer(v.Nom, 200),
		Fabricant: tronquer(v.Modele, 200), Source: source}, quand)
}
