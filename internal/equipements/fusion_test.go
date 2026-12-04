package equipements

import (
	"context"
	"testing"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestFusionParSerie (décision 2, Review Focus 3) : le même switch vu par
// le scan, comme voisin CDP d'un autre équipement, par SSH puis en console
// forme une seule entrée ; les candidats sont rattachés à sa série, et
// seule la lecture en console déclare son adresse.
func TestFusionParSerie(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`INSERT INTO candidats (site_id, boitier_id, adresse, fabricant, source, ports, vu_le) VALUES (1, 1, '192.0.2.10', 'Cisco', 'scan', '22', 1)`); err != nil {
		t.Fatal(err)
	}
	// Le routeur, en console 2, voit le switch en CDP.
	b.exec("h-rtr", 1, "console:console2")
	b.donnees(1, "h-rtr", 1, true,
		`@equipement serie=FGL1111 nom=RTR-NORD modele=ISR4331 version=17.9.4`,
		`@voisin nom=SW-CLINIQUE modele="cisco C9200L" adresse=192.0.2.10 port_local=Gi0/0/1 port_distant=Gi1/0/48 protocole=CDP`)
	if n := b.entier(`SELECT COUNT(*) FROM candidats WHERE adresse = '192.0.2.10' AND source = 'cdp'`); n != 1 {
		t.Fatalf("%d candidats CDP", n)
	}
	// Lu par SSH vers l'adresse du scan : non déclarée.
	b.exec("h-ssh", 1, "ssh:192.0.2.10")
	b.donnees(1, "h-ssh", 1, true, `@equipement serie=FOC2741X0AB nom=SW-CLINIQUE modele=C9200L-24P version=17.9.4`)
	if v := b.declaree("FOC2741X0AB", "ssh", "192.0.2.10"); v != 0 {
		t.Fatalf("adresse du scan déclarée : %d", v)
	}
	// Puis en console : l'adresse lue est déclarée.
	b.exec("h-con", 1, "console:console1")
	b.donnees(1, "h-con", 1, true, `@equipement serie=FOC2741X0AB nom=SW-CLINIQUE modele=C9200L-24P version=17.9.4 adresse=192.0.2.10`)

	if n := b.entier(`SELECT COUNT(*) FROM equipements`); n != 2 {
		t.Fatalf("%d équipements, 2 attendus", n)
	}
	sw := b.id("FOC2741X0AB")
	if n := b.entier(`SELECT COUNT(*) FROM candidats WHERE adresse = '192.0.2.10' AND (equipement_id IS NULL OR equipement_id != ?)`, sw); n != 0 {
		t.Fatalf("%d candidats non rattachés", n)
	}
	if v := b.declaree("FOC2741X0AB", "ssh", "192.0.2.10"); v != 1 {
		t.Fatalf("adresse lue en console non déclarée : %d", v)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipement_connexions WHERE equipement_id = ? AND type = 'console' AND boitier_id = 1 AND port_id = 'console1' AND declaree = 1`, sw); n != 1 {
		t.Fatalf("connexion console : %d", n)
	}
	if s := b.texte(`SELECT adresse_gestion || ' ' || famille || ' ' || site_id FROM equipements WHERE id = ?`, sw); s != "192.0.2.10 cisco-iosxe 1" {
		t.Fatalf("équipement : %q", s)
	}
	if e := b.evenements(evenements.EquipementNouveau, 2); len(e) != 2 || e[0].Detail["serie"] != "FGL1111" || e[1].Detail["serie"] != "FOC2741X0AB" {
		t.Fatalf("événements %+v", e)
	}
}

// TestResoudreSansCandidat : des lignes sans série reçues d'un port
// console vont au dernier équipement lu sur ce port, jamais à un candidat,
// même vu plus récemment.
func TestResoudreSansCandidat(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO equipements (id, serie, candidat) VALUES (20, 'FOC20', 0), (21, 'CAND-21', 1)`,
		`INSERT INTO equipement_connexions (equipement_id, type, boitier_id, port_id, source, declaree, vu_le) VALUES
			(20, 'console', 1, 'console1', 'console', 1, 100), (21, 'console', 1, 'console1', 'console', 1, 200)`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := b.d.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := resoudre(context.Background(), tx, origine{boitierID: 1, connexion: "console:console1"})
	if err != nil || id != 20 {
		t.Fatalf("résolu %d (%v), 20 attendu", id, err)
	}
}

// TestMemeNomDeuxSeries : deux équipements de même nom mais de séries
// différentes restent deux.
func TestMemeNomDeuxSeries(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-a", 1, "console:console1")
	b.donnees(1, "h-a", 1, true, `@equipement serie=FOC1 nom=Switch modele=C2960X`)
	b.exec("h-b", 1, "console:console2")
	b.donnees(1, "h-b", 1, true, `@equipement serie=FOC2 nom=Switch modele=C2960X`)
	if n := b.entier(`SELECT COUNT(*) FROM equipements WHERE nom = 'Switch'`); n != 2 {
		t.Fatalf("%d équipements « Switch », 2 attendus", n)
	}
	if b.id("FOC1") == b.id("FOC2") {
		t.Fatal("séries confondues")
	}
}

// TestAdresseChangee : l'adresse suit la série ; l'ancienne n'est plus
// déclarée ; une adresse lue sur une connexion non déclarée ne déclare rien
// ni ne remplace l'adresse de gestion.
func TestAdresseChangee(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW adresse=192.0.2.10`)
	b.exec("h-2", 1, "console:console1")
	b.donnees(1, "h-2", 1, true, `@equipement serie=FOC1 nom=SW adresse=192.0.2.11`)
	if v := b.declaree("FOC1", "ssh", "192.0.2.11"); v != 1 {
		t.Fatalf("nouvelle adresse : %d", v)
	}
	if v := b.declaree("FOC1", "ssh", "192.0.2.10"); v != 0 {
		t.Fatalf("ancienne adresse encore déclarée : %d", v)
	}
	b.exec("h-3", 1, "ssh:203.0.113.5")
	b.donnees(1, "h-3", 1, true, `@equipement serie=FOC1 nom=SW adresse=192.0.2.12`)
	if v := b.declaree("FOC1", "ssh", "192.0.2.12"); v != 0 {
		t.Fatalf("adresse lue sur une connexion libre déclarée : %d", v)
	}
	if v := b.declaree("FOC1", "ssh", "203.0.113.5"); v != 0 {
		t.Fatalf("connexion libre déclarée : %d", v)
	}
	if s := b.texte(`SELECT adresse_gestion FROM equipements WHERE serie = 'FOC1'`); s != "192.0.2.11" {
		t.Fatalf("adresse de gestion %q", s)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipements`); n != 1 {
		t.Fatalf("%d équipements", n)
	}
	// Un autre équipement prend l'adresse : l'ancien la perd.
	b.exec("h-4", 1, "console:console2")
	b.donnees(1, "h-4", 1, true, `@equipement serie=FOC2 nom=SW2 adresse=192.0.2.11`)
	if v := b.declaree("FOC1", "ssh", "192.0.2.11"); v != 0 {
		t.Fatalf("adresse reprise encore déclarée sur l'ancien : %d", v)
	}
}

// TestCandidatRattache : un candidat sans série est rattaché dès qu'une
// connexion lit sa série ; ajouté à la main, il déclare son adresse, venu
// du scan, non. Les parties suivantes d'une exécution, sans @equipement,
// vont au même équipement et au même instantané.
func TestCandidatRattache(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`INSERT INTO candidats (id, site_id, adresse, nom, source, ajoute_par, vu_le) VALUES (1, 1, '192.0.2.20', 'baie B', 'manuel', 1, 1),
		(2, 1, '192.0.2.21', '', 'scan', NULL, 1)`); err != nil {
		t.Fatal(err)
	}
	b.exec("h-m", 1, "ssh:192.0.2.20")
	b.donnees(1, "h-m", 1, false, `@equipement serie=MAN1 nom=SW-B`, `@interface nom=Gi1/0/1 etat=up`)
	b.donnees(1, "h-m", 2, true, `@interface nom=Gi1/0/2 etat=down`, `@vlan id=10 nom=Voix`)
	b.exec("h-s", 1, "ssh:192.0.2.21")
	b.donnees(1, "h-s", 1, true, `@equipement serie=SCAN1 nom=SW-C`)

	if n := b.entier(`SELECT equipement_id FROM candidats WHERE id = 1`); n != b.id("MAN1") {
		t.Fatalf("candidat manuel rattaché à %d", n)
	}
	if n := b.entier(`SELECT equipement_id FROM candidats WHERE id = 2`); n != b.id("SCAN1") {
		t.Fatalf("candidat du scan rattaché à %d", n)
	}
	if v := b.declaree("MAN1", "ssh", "192.0.2.20"); v != 1 {
		t.Fatalf("adresse ajoutée à la main : %d", v)
	}
	if v := b.declaree("SCAN1", "ssh", "192.0.2.21"); v != 0 {
		t.Fatalf("adresse du scan : %d", v)
	}
	m := b.id("MAN1")
	if n := b.entier(`SELECT COUNT(DISTINCT lu_le) FROM equipement_interfaces WHERE equipement_id = ?`, m); n != 1 {
		t.Fatalf("%d instantanés pour une exécution", n)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipement_interfaces WHERE equipement_id = ?`, m); n != 2 {
		t.Fatalf("%d interfaces", n)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipement_vlans WHERE equipement_id = ?`, m); n != 1 {
		t.Fatalf("%d VLAN", n)
	}
	if n := b.entier(`SELECT lignes FROM equipement_executions WHERE execution_id = 'h-m'`); n != 4 {
		t.Fatalf("%d lignes comptées", n)
	}
}

// TestDonneesDUnAutreBoitier : un boîtier ne range pas de lignes dans
// l'exécution d'un autre.
func TestDonneesDUnAutreBoitier(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, false, `@equipement serie=FOC1 nom=SW`)
	b.donnees(2, "h-1", 2, true, `@interface nom=Gi1/0/9 etat=up`, `@equipement serie=PIRATE nom=X`)
	if n := b.entier(`SELECT COUNT(*) FROM equipement_interfaces`); n != 0 {
		t.Fatalf("%d interfaces rangées depuis un autre boîtier", n)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipements WHERE serie = 'PIRATE'`); n != 0 {
		t.Fatal("équipement créé depuis un autre boîtier")
	}
}
