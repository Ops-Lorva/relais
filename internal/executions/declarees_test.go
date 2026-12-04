package executions

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/formulaire"
)

// TestDeclareeParConnexion (décision du 04/12) : l'adresse de gestion
// d'un équipement ne déclare plus rien par elle-même ; seule une connexion
// marquée declaree (lue en console, ajoutée par un humain) ou un candidat
// ajouté à la main sur le site le fait, pour le formulaire comme pour
// LancerSysteme. Le reste est proposé, sans coffre.
func TestDeclareeParConnexion(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	for _, q := range []string{
		// Adresse de gestion seule (écrite par la passerelle ou une découverte).
		`INSERT INTO equipements (serie, nom, adresse_gestion, boitier_id, site_id) VALUES ('FOC3', 'sw-etage', '192.0.2.3', 1, 1)`,
		// Connexion découverte, non déclarée.
		`INSERT INTO equipements (serie, nom, adresse_gestion, boitier_id, site_id) VALUES ('FOC4', 'sw-bas', '192.0.2.4', 1, 1)`,
		`INSERT INTO equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree)
			SELECT id, 'ssh', 1, '192.0.2.4', 'scan', 0 FROM equipements WHERE serie = 'FOC4'`,
		// Candidats : l'un ajouté à la main sur le site, l'autre du scan,
		// le troisième à la main mais retiré, le dernier sur un autre site.
		`INSERT INTO candidats (site_id, boitier_id, adresse, source, ajoute_par) VALUES (1, NULL, '192.0.2.5', 'manuel', 1),
			(1, 1, '192.0.2.6', 'scan', NULL), (2, NULL, '198.51.100.7', 'manuel', 2)`,
		`INSERT INTO candidats (site_id, adresse, source, ajoute_par, retire_le) VALUES (1, '192.0.2.8', 'manuel', 1, 5)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	bt, err := (&hub{d: b.d}).lireBoitier(ctx, lea, 1)
	if err != nil {
		t.Fatal(err)
	}
	options, declarees, err := (&hub{d: b.d}).connexions(ctx, lea, bt)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"ssh:192.0.2.2", "ssh:192.0.2.5", "telnet:192.0.2.5"} {
		if !slices.Contains(declarees, v) {
			t.Errorf("%s non déclarée : %v", v, declarees)
		}
	}
	for _, v := range []string{"ssh:192.0.2.3", "ssh:192.0.2.4", "ssh:192.0.2.6", "ssh:192.0.2.8", "ssh:198.51.100.7", "ssh:198.51.100.2"} {
		if slices.Contains(declarees, v) {
			t.Errorf("%s déclarée : %v", v, declarees)
		}
	}
	if !slices.ContainsFunc(options, func(o formulaire.Option) bool { return o.Valeur == "ssh:192.0.2.3" }) {
		t.Errorf("équipement à adresse de gestion non proposé : %+v", options)
	}

	for _, c := range []struct {
		connexion string
		attendu   error
	}{
		{"ssh:192.0.2.2", nil},
		{"ssh:192.0.2.5", nil},
		{"telnet:192.0.2.5", nil},
		{"ssh:192.0.2.3", ErrNonDeclaree},
		{"ssh:192.0.2.4", ErrNonDeclaree},
		{"ssh:192.0.2.6", ErrNonDeclaree},
		{"ssh:192.0.2.8", ErrNonDeclaree},
	} {
		if _, err := LancerSysteme(ctx, b.d, 1, scriptSauvegard, nil, g, c.connexion, DeclencheurSysteme); !errors.Is(err, c.attendu) {
			t.Errorf("%s : %v, %v attendue", c.connexion, err, c.attendu)
		}
		if ok, err := ConnexionDeclaree(ctx, b.d, 1, c.connexion); err != nil || ok != (c.attendu == nil) {
			t.Errorf("ConnexionDeclaree(%s) = %v %v", c.connexion, ok, err)
		}
	}
	if ok, err := ConnexionDeclaree(ctx, b.d, 1, "console:console1"); err != nil || !ok {
		t.Errorf("port console : %v %v", ok, err)
	}
}
