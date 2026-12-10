package store

import "testing"

// Migration 850 puts each account of an existing database into the group
// of its role, then keeps role and group consistent.
func TestGroupesDroitsSurBaseExistante(t *testing.T) {
	db, _ := ouvrirBase061(t)
	var comptes, faux int
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(groupe_droits_id IS NOT CASE role WHEN 'admin' THEN 1 ELSE 2 END), 0) FROM utilisateurs`).Scan(&comptes, &faux); err != nil {
		t.Fatal(err)
	}
	if comptes == 0 || faux != 0 {
		t.Fatalf("%d comptes, %d hors du groupe de leur rôle", comptes, faux)
	}
	if _, err := db.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('nina@example.test', 'Nina', 'technicien', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	var groupe int
	var droits string
	lire := func() {
		t.Helper()
		if err := db.QueryRow(`SELECT u.groupe_droits_id, d.droits FROM utilisateurs u JOIN utilisateur_droits d ON d.utilisateur_id = u.id WHERE u.email = 'nina@example.test'`).Scan(&groupe, &droits); err != nil {
			t.Fatal(err)
		}
	}
	if lire(); groupe != 2 || droits == "" {
		t.Fatalf("technicien créé par son rôle : groupe %d, droits %q", groupe, droits)
	}
	if _, err := db.Exec(`UPDATE utilisateurs SET groupe_droits_id = 1 WHERE email = 'nina@example.test'`); err != nil {
		t.Fatal(err)
	}
	var role string
	if err := db.QueryRow(`SELECT role FROM utilisateurs WHERE email = 'nina@example.test'`).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("rôle après passage au groupe 1 : %q (%v)", role, err)
	}
	var orphelins int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&orphelins); err != nil || orphelins != 0 {
		t.Fatalf("clés étrangères : %d (%v)", orphelins, err)
	}
}
