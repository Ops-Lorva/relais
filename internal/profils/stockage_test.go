package profils

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// creerUtilisateur ajoute un utilisateur actif et le rend.
func creerUtilisateur(t *testing.T, d *app.Deps, email, nom, role string, tousSites bool, sites ...int64) *app.Utilisateur {
	t.Helper()
	tous := 0
	if tousSites {
		tous = 1
	}
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, cree_le) VALUES (?, ?, ?, ?, 'x', ?)`,
		email, nom, role, tous, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, s := range sites {
		if _, err := d.DB.Exec(`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, ?)`, id, s); err != nil {
			t.Fatal(err)
		}
	}
	return &app.Utilisateur{ID: id, Nom: nom, Email: email, Role: role, Droits: droits.Technicien(), TousSites: tousSites, Sites: sites}
}

// creerSite ajoute un site et rend son ID.
func creerSite(t *testing.T, d *app.Deps, nom string) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO sites (nom, cree_le) VALUES (?, 1)`, nom)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// creerBoitier ajoute un boîtier, sur le site donné ou sans site.
func creerBoitier(t *testing.T, d *app.Deps, nom string, site *int64) int64 {
	t.Helper()
	res, err := d.DB.Exec(`INSERT INTO boitiers (nom, site_id, cree_le) VALUES (?, ?, 1)`, nom, site)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// profilFixe rend un profil valide en adresse fixe sur eth0.
func profilFixe(nom, adresse string) agentproto.Profil {
	return agentproto.Profil{
		Nom:        nom,
		Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{adresse + "/24"}}},
		DNS:        []string{"192.0.2.53"},
	}
}

func acteur(u *app.Utilisateur) Acteur { return Acteur{ID: &u.ID, Nom: u.Nom} }

func noms(ls []Ligne) []string {
	var n []string
	for _, l := range ls {
		n = append(n, l.Profil.Nom)
	}
	return n
}

func egales(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func compter(t *testing.T, d *app.Deps, requete string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(requete, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestModeleDeSite(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	ada := creerUtilisateur(t, d, "ada@example.test", "Ada", "admin", true)
	nord, sud := creerSite(t, d, "Nord"), creerSite(t, d, "Sud")
	boitier := creerBoitier(t, d, "Relais-01", &nord)
	autre := creerBoitier(t, d, "Relais-02", &sud)

	modele, err := Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Atelier", "192.0.2.10"), "hub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, profilFixe("Atelier", "192.0.2.11"), "hub"); !errors.Is(err, ErrNomPris) {
		t.Errorf("nom pris : %v", err)
	}
	if _, err := Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, 0, profilFixe("Bureau", "198.51.100.10"), "hub"); err != nil {
		t.Fatal(err)
	}
	if _, err := Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, 0, agentproto.Profil{Nom: "vide"}, "hub"); !errors.Is(err, ErrInvalide) {
		t.Errorf("profil invalide : %v", err)
	}

	ls, _, err := Liste(ctx, d, boitier)
	if err != nil || !egales(noms(ls), []string{"Atelier", "Bureau"}) {
		t.Fatalf("liste du boîtier : %v %v", noms(ls), err)
	}
	if ls, _, _ := Liste(ctx, d, autre); len(ls) != 0 {
		t.Errorf("le modèle du Nord part au Sud : %v", noms(ls))
	}

	// Modifier un modèle crée une version ; l'ancienne reste, remplacée.
	p := profilFixe("Atelier", "192.0.2.20")
	nouveau, err := Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &nord}, modele.ID, p, "hub")
	if err != nil || nouveau.Profil.Version != 2 || nouveau.ID == modele.ID {
		t.Fatalf("modification : %+v %v", nouveau, err)
	}
	if _, err := Enregistrer(ctx, d, acteur(ada), Cible{SiteID: &sud}, nouveau.ID, p, "hub"); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("modèle modifié depuis un autre site : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM profils_reseau WHERE id = ? AND remplace_le IS NOT NULL`, modele.ID); n != 1 {
		t.Error("ancienne version perdue")
	}
	// Retirer ne supprime rien.
	if err := Retirer(ctx, d, acteur(ada), Cible{SiteID: &nord}, nouveau.ID); err != nil {
		t.Fatal(err)
	}
	if ls, _, _ := Liste(ctx, d, boitier); !egales(noms(ls), []string{"Bureau"}) {
		t.Errorf("après retrait : %v", noms(ls))
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM profils_reseau`); n != 3 {
		t.Errorf("%d lignes, 3 attendues (rien n'est supprimé)", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action LIKE 'profiles.audit.%' AND acteur_id = ?`, ada.ID); n != 4 {
		t.Errorf("%d lignes de journal, 4 attendues", n)
	}
}
