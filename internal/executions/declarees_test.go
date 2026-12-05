package executions

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/formulaire"
)

// TestDeclareesNouvelleTable (refonte 0.7) : seules les adresses de
// connexions_declarees non retirées du boîtier sont déclarées (ssh comme
// telnet), pour le formulaire comme pour LancerSysteme ; l'inventaire
// (connexion marquée declaree, candidat ajouté à la main, adresse de
// gestion) ne déclare plus rien, ni une adresse d'un autre boîtier du site.
func TestDeclareesNouvelleTable(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin-nord", "MotDePasseDuCoffre")
	for _, q := range []string{
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'ssh', '192.0.2.5', 1), (1, 'telnet', '192.0.2.5', 1),
			(3, 'ssh', '192.0.2.9', 1)`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le, retiree_le) VALUES (1, 'ssh', '192.0.2.8', 1, 2)`,
		// L'inventaire de 0.6.1 ne déclare plus.
		`INSERT INTO archive_equipements (serie, nom, adresse_gestion, boitier_id, site_id) VALUES ('FOC3', 'sw-etage', '192.0.2.3', 1, 1)`,
		`INSERT INTO archive_equipements (serie, nom, adresse_gestion, boitier_id, site_id) VALUES ('FOC4', 'sw-bas', '192.0.2.4', 1, 1)`,
		`INSERT INTO archive_equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree)
			SELECT id, 'ssh', 1, '192.0.2.4', 'manuel', 1 FROM archive_equipements WHERE serie = 'FOC4'`,
		`INSERT INTO archive_candidats (site_id, boitier_id, adresse, source, ajoute_par) VALUES (1, NULL, '192.0.2.6', 'manuel', 1), (1, 1, '192.0.2.7', 'manuel', 1)`,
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
	for _, v := range []string{"ssh:192.0.2.3", "ssh:192.0.2.4", "ssh:192.0.2.6", "telnet:192.0.2.6", "ssh:192.0.2.7",
		"ssh:192.0.2.8", "ssh:192.0.2.9", "ssh:198.51.100.2"} {
		if slices.Contains(declarees, v) {
			t.Errorf("%s déclarée : %v", v, declarees)
		}
	}
	// Sans inventaire, l'adresse de gestion d'un équipement n'est plus
	// proposée (F9) ; les adresses déclarées le sont, avec leur nom.
	for _, v := range []string{"ssh:192.0.2.3", "ssh:192.0.2.4", "ssh:198.51.100.2"} {
		if slices.ContainsFunc(options, func(o formulaire.Option) bool { return o.Valeur == v }) {
			t.Errorf("%s proposée depuis l'inventaire : %+v", v, options)
		}
	}
	if !slices.ContainsFunc(options, func(o formulaire.Option) bool { return o.Valeur == "ssh:192.0.2.5" }) {
		t.Errorf("adresse déclarée non proposée : %+v", options)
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
		{"ssh:192.0.2.7", ErrNonDeclaree},
		{"ssh:192.0.2.8", ErrNonDeclaree},
		{"ssh:192.0.2.9", ErrNonDeclaree},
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
