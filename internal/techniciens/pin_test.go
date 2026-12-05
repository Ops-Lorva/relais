package techniciens

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/pin"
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
	return &app.Utilisateur{ID: id, Nom: nom, Email: email, Role: role, TousSites: tousSites, Sites: sites}
}

// capturerLogs redirige le log standard pendant le test.
func capturerLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	ancien := log.Writer()
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(ancien) })
	return &b
}

// contenuBase rend tout le texte de la base : chaque colonne de chaque
// ligne de chaque table, BLOB compris.
func contenuBase(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	var b strings.Builder
	for _, table := range tables {
		lignes, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := lignes.Columns()
		for lignes.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			lignes.Scan(ptrs...)
			for _, v := range vals {
				switch x := v.(type) {
				case []byte:
					b.Write(x)
				case string:
					b.WriteString(x)
				}
				b.WriteByte('|')
			}
		}
		lignes.Close()
	}
	return b.String()
}

// empreinteStockee ouvre l'empreinte scellée de l'utilisateur.
func empreinteStockee(t *testing.T, d *app.Deps, id int64) empreinteScellee {
	t.Helper()
	var scelle []byte
	if err := d.DB.QueryRow(`SELECT pin_empreinte FROM utilisateurs WHERE id = ?`, id).Scan(&scelle); err != nil {
		t.Fatal(err)
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		t.Fatal(err)
	}
	var e empreinteScellee
	if err := json.Unmarshal(clair, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPINJamaisEnClair(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	logs := capturerLogs(t)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	marc := creerUtilisateur(t, d, "marc@example.test", "Marc", "technicien", true)

	tire, err := TirerPIN(ctx, d, lea)
	if err != nil {
		t.Fatal(err)
	}
	if len(tire) != 8 || !pin.ValideNouveau(tire) || pin.Trivial(tire) {
		t.Fatalf("PIN tiré %q", tire)
	}
	const choisi = "48151623"
	if err := ChoisirPIN(ctx, d, marc, choisi); err != nil {
		t.Fatal(err)
	}

	base := contenuBase(t, d.DB)
	for _, p := range []string{tire, choisi} {
		if strings.Contains(base, p) {
			t.Errorf("PIN %q trouvé en base", p)
		}
		if strings.Contains(logs.String(), p) {
			t.Errorf("PIN %q trouvé dans les logs", p)
		}
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action IN ('journal.pin_renewed', 'journal.pin_chosen')`).Scan(&n)
	if n != 2 {
		t.Errorf("%d lignes de journal, 2 attendues", n)
	}
	for _, u := range []*app.Utilisateur{lea, marc} {
		defini, le, err := EtatPIN(ctx, d, u.ID)
		if err != nil || !defini || le == 0 {
			t.Errorf("%s : EtatPIN = %v %d %v", u.Nom, defini, le, err)
		}
	}
}

func TestPINTrivialRefuse(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	for p, veut := range map[string]error{
		"12345678": ErrPINTrivial, "00000000": ErrPINTrivial, "12121212": ErrPINTrivial,
		"12345": ErrPINFormat, "12a45678": ErrPINFormat, "1234567890123": ErrPINFormat,
		// Moins de 8 chiffres : refusé pour un nouveau PIN (E1).
		"583920": ErrPINFormat, "5839201": ErrPINFormat,
	} {
		if err := ChoisirPIN(ctx, d, lea, p); !errors.Is(err, veut) {
			t.Errorf("%q : %v, %v attendue", p, err, veut)
		}
	}
	if defini, _, _ := EtatPIN(ctx, d, lea.ID); defini {
		t.Error("PIN enregistré malgré les refus")
	}
}

func TestMemePINDeuxUtilisateurs(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	marc := creerUtilisateur(t, d, "marc@example.test", "Marc", "technicien", true)
	const p = "58392047"
	if err := ChoisirPIN(ctx, d, lea, p); err != nil {
		t.Fatal(err)
	}
	if err := ChoisirPIN(ctx, d, marc, p); err != nil {
		t.Fatalf("même PIN refusé : %v", err)
	}
	a, b := empreinteStockee(t, d, lea.ID), empreinteStockee(t, d, marc.ID)
	if bytes.Equal(a.KDF.Sel, b.KDF.Sel) || bytes.Equal(a.Empreinte, b.Empreinte) {
		t.Error("sels ou empreintes identiques")
	}
}

func TestPINVerifiableParLeBoitier(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	boitier := creerBoitier(t, d, "Relais-01", nil)
	p, err := TirerPIN(ctx, d, lea)
	if err != nil {
		t.Fatal(err)
	}
	liste, err := Liste(ctx, d, boitier)
	if err != nil {
		t.Fatal(err)
	}
	if len(liste) != 1 {
		t.Fatalf("liste : %+v", liste)
	}
	envoyee, err := base64.StdEncoding.DecodeString(liste[0].Empreinte)
	if err != nil {
		t.Fatal(err)
	}
	calculee, err := pin.Empreinte(p, liste[0].KDF)
	if err != nil {
		t.Fatal(err)
	}
	if !pin.Egal(calculee, envoyee) {
		t.Error("empreinte envoyée non vérifiable avec le PIN")
	}
	if liste[0].Identifiant != "lea" || liste[0].Nom != "Léa" || liste[0].UtilisateurID != lea.ID {
		t.Errorf("technicien : %+v", liste[0])
	}
}

func TestIdentifiantParDefautEtDoublon(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	lea := creerUtilisateur(t, d, "Lea.Martin@example.test", "Léa", "admin", true)
	lea2 := creerUtilisateur(t, d, "lea.martin@example.org", "Léa M.", "technicien", true)
	bizarre := creerUtilisateur(t, d, "é+x@example.test", "X", "technicien", true)

	if id, err := Identifiant(ctx, d, lea.ID); err != nil || id != "lea.martin" {
		t.Fatalf("Identifiant = %q, %v", id, err)
	}
	if id, _ := Identifiant(ctx, d, lea.ID); id != "lea.martin" {
		t.Errorf("identifiant non stable : %q", id)
	}
	if id, err := Identifiant(ctx, d, lea2.ID); err != nil || id != "lea.martin2" {
		t.Errorf("doublon : %q, %v", id, err)
	}
	if id, err := Identifiant(ctx, d, bizarre.ID); err != nil || len(id) < 2 || len(id) > 32 {
		t.Errorf("identifiant court : %q, %v", id, err)
	}

	if err := ChangerIdentifiant(ctx, d, lea2, "LEA.MARTIN"); !errors.Is(err, ErrIdentifiantPris) {
		t.Errorf("identifiant pris : %v", err)
	}
	for _, mauvais := range []string{"a", "avec espace", "é", strings.Repeat("a", 33)} {
		if err := ChangerIdentifiant(ctx, d, lea2, mauvais); !errors.Is(err, ErrIdentifiantFormat) {
			t.Errorf("%q : %v", mauvais, err)
		}
	}
	if err := ChangerIdentifiant(ctx, d, lea2, "Lm"); err != nil {
		t.Fatal(err)
	}
	if id, _ := Identifiant(ctx, d, lea2.ID); id != "lm" {
		t.Errorf("après changement : %q", id)
	}
	if _, err := Identifiant(ctx, d, 999); !errors.Is(err, ErrUtilisateurInconnu) {
		t.Errorf("inconnu : %v", err)
	}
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

// TestPINAChanger : un PIN d'avant la règle des 8 chiffres est marqué à
// changer (migration) ; un PIN tiré ou choisi depuis ne l'est pas.
func TestPINAChanger(t *testing.T) {
	ctx := context.Background()
	d := apptest.Deps(t)
	lea := creerUtilisateur(t, d, "lea@example.test", "Léa", "admin", true)
	if court, err := PINAChanger(ctx, d, lea.ID); err != nil || court {
		t.Fatalf("sans PIN : %v %v", court, err)
	}
	if err := ChoisirPIN(ctx, d, lea, "58392047"); err != nil {
		t.Fatal(err)
	}
	if court, err := PINAChanger(ctx, d, lea.ID); err != nil || court {
		t.Fatalf("PIN de 8 chiffres : %v %v", court, err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET pin_a_changer = 1 WHERE id = ?`, lea.ID); err != nil {
		t.Fatal(err)
	}
	if court, _ := PINAChanger(ctx, d, lea.ID); !court {
		t.Fatal("PIN ancien non signalé")
	}
	if _, err := TirerPIN(ctx, d, lea); err != nil {
		t.Fatal(err)
	}
	if court, _ := PINAChanger(ctx, d, lea.ID); court {
		t.Fatal("PIN tiré encore signalé")
	}
}
