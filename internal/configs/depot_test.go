package configs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// instantEssai est l'heure des dépôts de test : 08:30 UTC, 09:30 à Paris.
var instantEssai = time.Date(2026, 12, 5, 8, 30, 0, 0, time.UTC)

// Banc : deux sites, un boîtier par site et un boîtier sans site ;
// executions sur la console1 du boîtier 1, sur une adresse déclarée du
// boîtier 2 (nommée « coeur-est ») et sur le boîtier sans site ; fuseau
// réglé : Europe/Paris ; horloge arrêtée à instantEssai.
func preparer(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Site Nord'), (2, 'Site Est')`,
		`INSERT INTO boitiers (id, nom, site_id, jeton_hash) VALUES (1, 'Relais-01', 1, '` + store.HashJeton("jeton-1") + `'),
			(2, 'Relais-02', 2, '` + store.HashJeton("jeton-2") + `'), (3, 'Relais-03', NULL, '` + store.HashJeton("jeton-3") + `')`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'usb-adaptateur'), (3, 'console1', 'usb-adaptateur')`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, nom_choisi, ajoutee_le) VALUES (2, 'ssh', '198.51.100.2', 'coeur-est', 0)`,
		`INSERT INTO executions (id, boitier_id, site_id, slug, version, origine, connexion, etat, debut) VALUES
			('h-0000000000000001', 1, 1, 'sauvegarde', '1.0.0', 'hub', 'console:console1', 'ok', 1),
			('h-0000000000000002', 2, 2, 'sauvegarde', '1.0.0', 'hub', 'ssh:198.51.100.2', 'ok', 1),
			('h-0000000000000003', 3, NULL, 'sauvegarde', '1.0.0', 'hub', 'console:console1', 'ok', 1)`,
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau', 'Europe/Paris', 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	maintenant = func() time.Time { return instantEssai }
	t.Cleanup(func() { maintenant = time.Now })
	return d
}

func configEssai(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/sw-etage2-running.txt")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rangement décrit un fichier de la bibliothèque : nom, site de son
// dossier (0 : bibliothèque), nom de son dossier, sensibilité du dossier.
type rangement struct {
	Nom      string
	Site     int64
	Dossier  string
	Sensible bool
}

func ranger(t *testing.T, d *app.Deps, fichierID int64) rangement {
	t.Helper()
	var r rangement
	if err := d.DB.QueryRow(`SELECT f.nom, IFNULL(o.site_id, 0), o.nom, o.sensible FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id WHERE f.id = ?`,
		fichierID).Scan(&r.Nom, &r.Site, &r.Dossier, &r.Sensible); err != nil {
		t.Fatalf("fichier %d : %v", fichierID, err)
	}
	return r
}

// contenuFichier rend le clair d'un fichier de la bibliothèque.
func contenuFichier(t *testing.T, d *app.Deps, fichierID int64) []byte {
	t.Helper()
	var chemin string
	if err := d.DB.QueryRow(`SELECT chemin FROM fichiers WHERE id = ?`, fichierID).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := d.Cles.Lecteur(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func deposerEssai(t *testing.T, d *app.Deps, boitier int64, exec, nom, typ string, contenu []byte) int64 {
	t.Helper()
	id, err := Deposer(context.Background(), d, boitier, exec, nom, typ, bytes.NewReader(contenu))
	if err != nil {
		t.Fatalf("%s : %v", nom, err)
	}
	return id
}

// TestDepotConfigEnFichierDuSite : une configuration déposée par un script
// devient <nom d'hôte>_<date>_<heure>.cfg (heure du fuseau réglé) dans le
// dossier Configurations, sensible, du site de l'exécution ; même contenu,
// chiffré au repos ; startup suffixé ; un doublon de nom prend -2 ; le nom
// lu de la console est noté.
func TestDepotConfigEnFichierDuSite(t *testing.T) {
	d := preparer(t)
	c := configEssai(t)
	id := deposerEssai(t, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, c)
	if r := ranger(t, d, id); r != (rangement{"sw-etage2_2026-12-05_0930.cfg", 1, "Configurations", true}) {
		t.Fatalf("rangement : %+v", r)
	}
	if !bytes.Equal(contenuFichier(t, d, id), c) {
		t.Fatal("contenu différent")
	}
	var chemin string
	d.DB.QueryRow(`SELECT chemin FROM fichiers WHERE id = ?`, id).Scan(&chemin)
	brut, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil || bytes.Contains(brut, []byte("hostname sw-etage2")) {
		t.Fatalf("configuration en clair sur disque (%v)", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1' AND nom_lu = 'sw-etage2'`); n != 1 {
		t.Error("nom lu de la console non noté")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'configs.audit.received' AND boitier_id = 1 AND detail LIKE '%sw-etage2_2026-12-05_0930.cfg%'`); n != 1 {
		t.Error("journal du dépôt absent")
	}

	startup := deposerEssai(t, d, 1, "h-0000000000000001", "startup.txt", agentproto.TypeDepotStartup, c)
	if r := ranger(t, d, startup); r.Nom != "sw-etage2_2026-12-05_0930-startup.cfg" || r.Site != 1 {
		t.Errorf("startup : %+v", r)
	}
	autre := deposerEssai(t, d, 1, "h-0000000000000001", "vlan.dat", agentproto.TypeDepotAutre, c)
	if r := ranger(t, d, autre); r.Nom != "sw-etage2_2026-12-05_0930-autre.cfg" || r.Site != 1 {
		t.Errorf("autre : %+v", r)
	}
	encore := deposerEssai(t, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, c)
	if r := ranger(t, d, encore); r.Nom != "sw-etage2_2026-12-05_0930-2.cfg" {
		t.Errorf("doublon : %+v", r)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id = 1 AND nom = 'Configurations'`); n != 1 {
		t.Errorf("%d dossiers Configurations au site 1", n)
	}

	// Sans hostname dans le fichier : le nom affiché de la connexion.
	sansNom := []byte("version 15.2\n!\ninterface Vlan1\n no shutdown\n")
	est := deposerEssai(t, d, 2, "h-0000000000000002", "running.txt", agentproto.TypeDepotRunning, sansNom)
	if r := ranger(t, d, est); r != (rangement{"coeur-est_2026-12-05_0930.cfg", 2, "Configurations", true}) {
		t.Errorf("site 2 : %+v", r)
	}
	// Ni hostname, ni nom de connexion utilisable : « config ».
	d.DB.Exec(`UPDATE connexions_declarees SET nom_choisi = 'cœur est'`)
	sans := deposerEssai(t, d, 2, "h-0000000000000002", "running.txt", agentproto.TypeDepotRunning, sansNom)
	if r := ranger(t, d, sans); r.Nom != "config_2026-12-05_0930.cfg" {
		t.Errorf("sans nom : %+v", r)
	}

	// Heure du fuseau : réglage illisible, le défaut du hub (Europe/Paris).
	d.DB.Exec(`UPDATE reglages SET valeur = 'Mars/Olympus' WHERE cle = 'fuseau'`)
	illisible := deposerEssai(t, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, c)
	if r := ranger(t, d, illisible); r.Nom != "sw-etage2_2026-12-05_0930-3.cfg" {
		t.Errorf("fuseau illisible : %+v", r)
	}
}

// TestDepotSansSiteResteALExecution : la configuration d'un boîtier sans
// site n'est rangée nulle part ; le dépôt reste attaché à l'exécution.
func TestDepotSansSiteResteALExecution(t *testing.T) {
	d := preparer(t)
	if id := deposerEssai(t, d, 3, "h-0000000000000003", "running.txt", agentproto.TypeDepotRunning, configEssai(t)); id != 0 {
		t.Fatalf("rangée : fichier %d", id)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`) + compter(t, d, `SELECT COUNT(*) FROM dossiers`); n != 0 {
		t.Errorf("%d fichiers ou dossiers créés", n)
	}
}

// TestNomFichierConfigHostile : un hostname hostile (chemin, balise, trop
// long) ne passe jamais dans le nom du fichier ni dans le nom lu.
func TestNomFichierConfigHostile(t *testing.T) {
	d := preparer(t)
	for i, hote := range []string{"../../x<y>", `a"b`, strings.Repeat("a", 64), "sw\x00nul"} {
		id := deposerEssai(t, d, 1, "h-0000000000000001", "running.txt", agentproto.TypeDepotRunning, []byte("hostname "+hote+"\n"))
		r := ranger(t, d, id)
		attendu := "config_2026-12-05_0930.cfg"
		if i > 0 {
			attendu = "config_2026-12-05_0930-" + string(rune('1'+i)) + ".cfg"
		}
		if r.Nom != attendu || r.Site != 1 || r.Dossier != "Configurations" {
			t.Errorf("%q : %+v", hote, r)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM ports_console WHERE nom_lu IS NOT NULL`); n != 0 {
		t.Error("nom lu hostile noté")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom LIKE '%/%' OR nom LIKE '%<%' OR nom LIKE '%"%' OR nom LIKE '%..%'`); n != 0 {
		t.Errorf("%d nom(s) hostile(s)", n)
	}
}

// TestDepotRefus : type inconnu, fichier trop gros, exécution d'un autre
// boîtier.
func TestDepotRefus(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	c := configEssai(t)
	if _, err := Deposer(ctx, d, 1, "h-0000000000000001", "x", "vlan", bytes.NewReader(c)); !errors.Is(err, ErrType) {
		t.Errorf("type : %v", err)
	}
	if _, err := Deposer(ctx, d, 2, "h-0000000000000001", "x", agentproto.TypeDepotRunning, bytes.NewReader(c)); !errors.Is(err, ErrExecution) {
		t.Errorf("autre boîtier : %v", err)
	}
	tailleMax = 8
	defer func() { tailleMax = 8 << 20 }()
	if _, err := Deposer(ctx, d, 1, "h-0000000000000001", "x", agentproto.TypeDepotRunning, bytes.NewReader(c)); !errors.Is(err, ErrTropGrosse) {
		t.Errorf("trop gros : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers`); n != 0 {
		t.Errorf("%d fichiers", n)
	}
}

func TestTypeDuNom(t *testing.T) {
	for nom, typ := range map[string]string{
		"sw-etage2-confg": "running", "startup-config": "startup", "sw1-running-config.txt": "running",
		"vlan.dat": "autre", "sw1.cfg": "running",
	} {
		if got := typeDuNom(nom); got != typ {
			t.Errorf("%s : %s, %s attendu", nom, got, typ)
		}
	}
}
