package configs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/store/storetest"
)

// base061 opens the 0.6.1 reference database with all migrations, and
// returns dependencies on its data folder and its test key.
func base061(t *testing.T) *app.Deps {
	t.Helper()
	chemin, dossier := storetest.Charger(t)
	db, err := store.Ouvrir(context.Background(), chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &app.Deps{DB: db, Cles: storetest.Cle(t), Cfg: app.Config{Donnees: dossier, TailleMaxEnvoi: 1 << 30}}
}

// clairOrigine returns the plaintext of a configuration's original file.
func clairOrigine(t *testing.T, d *app.Deps, id int64) []byte {
	t.Helper()
	var chemin string
	if err := d.DB.QueryRow(`SELECT chemin FROM archive_configs WHERE id = ?`, id).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	scelle, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		t.Fatalf("configuration %d : fichier d'origine : %v", id, err)
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		t.Fatal(err)
	}
	return clair
}

// nomAttendu is the expected file name of a configuration of the
// reference database (no time zone set: the hub's default, Europe/Paris).
func nomAttendu(hote string, recue int64, suffixe string) string {
	paris, _ := time.LoadLocation("Europe/Paris")
	return hote + "_" + time.Unix(recue, 0).In(paris).Format("2006-01-02_1504") + suffixe + ".cfg"
}

// TestConversionSurBase061: the 6 configurations of the reference
// database become 6 files, each in the (sensitive) Configurations folder
// of the site of the time, the configuration without a site in the
// results folder's; content identical to the original plaintext; original
// files in place; one mapping per configuration.
func TestConversionSurBase061(t *testing.T) {
	d := base061(t)
	if err := Convertir(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	attendus := map[int64]rangement{
		1: {nomAttendu("sw-nord-01", 1795000060, ""), 1, "Configurations", true},
		2: {nomAttendu("sw-nord-01", 1795500060, ""), 1, "Configurations", true},
		3: {nomAttendu("sw-nord-02", 1795200060, "-startup"), 1, "Configurations", true},
		4: {nomAttendu("rt-sud-01", 1795100060, ""), 2, "Configurations", true},
		5: {nomAttendu("sw-inconnu", 1795250000, ""), 1, "Configurations", true}, // site 1's "à classer"
		6: {nomAttendu("sw-libre-01", 1795300060, ""), 0, "Configurations", true},
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs_fichiers`); n != 6 {
		t.Fatalf("%d correspondances", n)
	}
	for id, attendu := range attendus {
		var fichier int64
		if err := d.DB.QueryRow(`SELECT fichier_id FROM configs_fichiers WHERE config_id = ? AND converti_le > 0`, id).Scan(&fichier); err != nil {
			t.Fatalf("configuration %d : %v", id, err)
		}
		if r := ranger(t, d, fichier); r != attendu {
			t.Errorf("configuration %d : %+v, attendu %+v", id, r, attendu)
		}
		if !bytes.Equal(contenuFichier(t, d, fichier), clairOrigine(t, d, id)) {
			t.Errorf("configuration %d : contenu différent du clair d'origine", id)
		}
	}
	// The folder without a site is under the retained results folder (2).
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id IS NULL AND nom = 'Configurations' AND parent_id = 2 AND sensible = 1`); n != 1 {
		t.Error("configurations sans site hors du dossier des résultats")
	}
	// Nothing in the archive changed; the other files stay.
	if n := compter(t, d, `SELECT COUNT(*) FROM archive_configs`); n != 6 {
		t.Errorf("%d configurations archivées", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id IN (1, 2)`); n != 2 {
		t.Error("fichiers de la bibliothèque 0.6.1 touchés")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("foreign_key_check : %d", n)
	}
}

// TestConversionIdempotente: a second call creates nothing; a cut in the
// middle (file written, mapping not yet set) is resumed without a
// duplicate; two configurations with the same name get -<id>.
func TestConversionIdempotente(t *testing.T) {
	d := base061(t)
	ctx := context.Background()
	// Same site, same host, same minute as configuration 1: name collision.
	if _, err := d.DB.Exec(`UPDATE archive_configs SET nom_hote = 'sw-nord-01', recue_le = 1795000075 WHERE id = 5`); err != nil {
		t.Fatal(err)
	}
	coupure := errors.New("coupure")
	avantCorrespondance = func(id int64) error {
		if id == 4 {
			return coupure
		}
		return nil
	}
	t.Cleanup(func() { avantCorrespondance = func(int64) error { return nil } })
	if err := Convertir(ctx, d); !errors.Is(err, coupure) {
		t.Fatalf("coupure : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs_fichiers`); n != 3 {
		t.Fatalf("%d correspondances avant la coupure, 3 attendues", n)
	}
	avantCorrespondance = func(int64) error { return nil }
	for range 2 {
		if err := Convertir(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs_fichiers`); n != 6 {
		t.Fatalf("%d correspondances", n)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE nom LIKE '%.cfg'`); n != 6 {
		t.Fatalf("%d fichiers de configuration, 6 attendus", n)
	}
	if n := compter(t, d, `SELECT COUNT(DISTINCT fichier_id) FROM configs_fichiers`); n != 6 {
		t.Fatalf("%d fichiers distincts", n)
	}
	var nom1, nom5 string
	d.DB.QueryRow(`SELECT f.nom FROM configs_fichiers c JOIN fichiers f ON f.id = c.fichier_id WHERE c.config_id = 1`).Scan(&nom1)
	d.DB.QueryRow(`SELECT f.nom FROM configs_fichiers c JOIN fichiers f ON f.id = c.fichier_id WHERE c.config_id = 5`).Scan(&nom5)
	if nom1 != nomAttendu("sw-nord-01", 1795000060, "") || nom5 != nomAttendu("sw-nord-01", 1795000060, "-5") {
		t.Errorf("collision : %q, %q", nom1, nom5)
	}
	// The original files are still there.
	for id := int64(1); id <= 6; id++ {
		clairOrigine(t, d, id)
	}
}
