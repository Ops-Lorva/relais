package sauvegardes

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

var instantRestauration = time.Date(2026, 12, 3, 15, 4, 5, 0, time.UTC)

// sauvegarder rend le chemin d'une archive du hub peuplé, base fermée
// ensuite (hub arrêté).
func sauvegarder(t *testing.T) (*app.Deps, string) {
	t.Helper()
	d := nouveauHub(t)
	peupler(t, d)
	a, err := Creer(context.Background(), d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	return d, filepath.Join(d.Cfg.Sauvegardes, a.Nom)
}

// etat rend la liste des fichiers du dossier de données (chemins
// relatifs), hors le verrou du hub.
func etat(t *testing.T, dossier string) []string {
	t.Helper()
	var l []string
	filepath.WalkDir(dossier, func(chemin string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Name() != fichierVerrouHub {
			rel, _ := filepath.Rel(dossier, chemin)
			l = append(l, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(l)
	return l
}

// reecrire copie l'archive src dans dst en laissant modifier son
// manifeste et ses entrées (nom → contenu, dans l'ordre de noms).
func reecrire(t *testing.T, src string, modifier func(m *Manifeste, noms *[]string, contenus map[string][]byte)) string {
	t.Helper()
	noms, contenus := lireArchive(t, src)
	m := manifesteDe(t, contenus)
	modifier(&m, &noms, contenus)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	contenus["manifest.json"] = b
	dst := filepath.Join(t.TempDir(), filepath.Base(src))
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, nom := range noms {
		w, err := z.Create(nom)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(contenus[nom])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return dst
}

// rienTouche vérifie qu'un refus n'a rien changé au dossier de données.
func rienTouche(t *testing.T, dossier string, avant []string) {
	t.Helper()
	if apres := etat(t, dossier); !slices.Equal(apres, avant) {
		t.Fatalf("dossier modifié :\navant %v\naprès %v", avant, apres)
	}
	if l, _ := filepath.Glob(filepath.Join(dossier, ".restauration-*")); len(l) > 0 {
		t.Fatalf("extraction laissée : %v", l)
	}
}

// TestAllerRetour : sauvegarder, modifier, restaurer rend l'état
// d'origine ; l'état modifié est déplacé dans avant-restauration-*.
func TestAllerRetour(t *testing.T) {
	d, archive := sauvegarder(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (nom, cree_le) VALUES ('Clinique Sud', 2)`); err != nil {
		t.Fatal(err)
	}
	ecrire(t, d, "bibliotheque/cd/nouveau.rlv", "ajouté après la sauvegarde")
	d.DB.Close()

	r, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration)
	if err != nil {
		t.Fatal(err)
	}
	if r.AncienEtat == "" || !strings.HasPrefix(filepath.Base(r.AncienEtat), "avant-restauration-") {
		t.Fatalf("rapport %+v", r)
	}
	if _, err := os.Stat(filepath.Join(r.AncienEtat, "bibliotheque", "cd", "nouveau.rlv")); err != nil {
		t.Fatalf("état modifié non conservé : %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.AncienEtat, "relais.db")); err != nil {
		t.Fatalf("ancienne base non conservée : %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.Cfg.Donnees, "bibliotheque", "cd", "nouveau.rlv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fichier ajouté après la sauvegarde toujours en place : %v", err)
	}
	b, err := os.ReadFile(filepath.Join(d.Cfg.Donnees, "bibliotheque", "ab", "fichier.rlv"))
	if err != nil {
		t.Fatal(err)
	}
	if clair, err := d.Cles.Ouvrir(b); err != nil || string(clair) != "image IOS" {
		t.Fatalf("fichier restauré : %q, %v", clair, err)
	}
	// L'ancien « avant-restauration » reste à sa place, hors de l'archive.
	if _, err := os.Stat(filepath.Join(d.Cfg.Donnees, "avant-restauration-2026.12.01_10.00.00", "relais.db")); err != nil {
		t.Fatalf("ancien état précédent déplacé : %v", err)
	}

	db, err := store.Ouvrir(context.Background(), filepath.Join(d.Cfg.Donnees, "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var sites []string
	rows, err := db.Query(`SELECT nom FROM sites ORDER BY nom`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		rows.Scan(&s)
		sites = append(sites, s)
	}
	rows.Close()
	if !slices.Equal(sites, []string{"Clinique Nord"}) {
		t.Fatalf("sites restaurés : %v", sites)
	}
	var action, acteur string
	if err := db.QueryRow(`SELECT action, acteur FROM journal ORDER BY id DESC LIMIT 1`).Scan(&action, &acteur); err != nil {
		t.Fatal(err)
	}
	if action != "journal.backup_restored" || acteur != LigneDeCommande.Nom {
		t.Fatalf("journal : %s par %s", action, acteur)
	}
}

// TestRestaurationVolumeVide : sur un dossier vide, --force n'est pas
// nécessaire et rien n'est mis de côté.
func TestRestaurationVolumeVide(t *testing.T) {
	d, archive := sauvegarder(t)
	cfg := d.Cfg
	cfg.Donnees = filepath.Join(t.TempDir(), "neuf")
	r, err := Restaurer(context.Background(), cfg, archive, "", false, instantRestauration)
	if err != nil {
		t.Fatal(err)
	}
	if r.AncienEtat != "" {
		t.Fatalf("état mis de côté sur un dossier vide : %s", r.AncienEtat)
	}
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "sessions", "1.cast.rlv")); err != nil {
		t.Fatal(err)
	}
}

// TestRestaurationSansForce : des données en place et pas de --force :
// refus, rien de touché.
func TestRestaurationSansForce(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	avant := etat(t, d.Cfg.Donnees)
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", false, instantRestauration); !errors.Is(err, ErrDonneesPresentes) {
		t.Fatalf("erreur %v, ErrDonneesPresentes attendue", err)
	}
	rienTouche(t, d.Cfg.Donnees, avant)
}

// TestAutreCle : une archive faite avec une autre clé maîtresse est refusée.
func TestAutreCle(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	avant := etat(t, d.Cfg.Donnees)
	cfg := d.Cfg
	cfg.Cle = []byte("relais-autre-cle-de-test-32-oct!")
	_, err := Restaurer(context.Background(), cfg, archive, "", true, instantRestauration)
	if !errors.Is(err, ErrAutreCle) {
		t.Fatalf("erreur %v, ErrAutreCle attendue", err)
	}
	rienTouche(t, d.Cfg.Donnees, avant)
}

// TestSchemaPlusRecent : une migration inconnue du binaire fait refuser
// l'archive, en disant quelle version installer.
func TestSchemaPlusRecent(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	avant := etat(t, d.Cfg.Donnees)
	futur := reecrire(t, archive, func(m *Manifeste, _ *[]string, _ map[string][]byte) {
		m.Migrations = append(m.Migrations, "999_futur.sql")
		m.VersionHub = "9.9.9"
	})
	_, err := Restaurer(context.Background(), d.Cfg, futur, "", true, instantRestauration)
	if !errors.Is(err, ErrSchemaPlusRecent) || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("erreur %v, ErrSchemaPlusRecent avec la version attendue", err)
	}
	rienTouche(t, d.Cfg.Donnees, avant)
}

// TestSommeFausse : une entrée altérée est découverte avant que rien ne
// bouge.
func TestSommeFausse(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	avant := etat(t, d.Cfg.Donnees)
	alteree := reecrire(t, archive, func(_ *Manifeste, _ *[]string, c map[string][]byte) {
		c["data/sessions/1.cast.rlv"] = []byte("altéré")
	})
	if _, err := Restaurer(context.Background(), d.Cfg, alteree, "", true, instantRestauration); err == nil {
		t.Fatal("archive altérée restaurée")
	}
	rienTouche(t, d.Cfg.Donnees, avant)

	absente := reecrire(t, archive, func(_ *Manifeste, noms *[]string, _ map[string][]byte) {
		*noms = slices.DeleteFunc(*noms, func(n string) bool { return n == "data/sources/1/element.rlv" })
	})
	if _, err := Restaurer(context.Background(), d.Cfg, absente, "", true, instantRestauration); err == nil {
		t.Fatal("archive incomplète restaurée")
	}
	rienTouche(t, d.Cfg.Donnees, avant)
}

// TestEntreeHorsManifeste : une entrée de l'archive absente du manifeste
// n'est jamais extraite.
func TestEntreeHorsManifeste(t *testing.T) {
	_, archive := sauvegarder(t)
	intruse := reecrire(t, archive, func(_ *Manifeste, noms *[]string, c map[string][]byte) {
		*noms = append(*noms, "data/intrus.txt", "../intrus.txt")
		c["data/intrus.txt"] = []byte("x")
		c["../intrus.txt"] = []byte("x")
	})
	cfg := app.Config{Donnees: filepath.Join(t.TempDir(), "neuf"), Cle: nouveauHub(t).Cfg.Cle}
	if _, err := Restaurer(context.Background(), cfg, intruse, "", false, instantRestauration); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "intrus.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("entrée hors manifeste extraite : %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfg.Donnees), "intrus.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("entrée hors manifeste extraite : %v", err)
	}
}

// TestCheminHostile : un chemin du manifeste qui sortirait du dossier de
// données, ou viserait la base ou un fichier réservé, fait refuser
// l'archive.
func TestCheminHostile(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	avant := etat(t, d.Cfg.Donnees)
	for _, chemin := range []string{"data/../../evade", "/etc/evade", "data//x", "data/./x", "data\\..\\evade",
		"data/relais.db", "data/.verrou", "data/avant-restauration-x/y", "autre/x", "data/x\x00y"} {
		hostile := reecrire(t, archive, func(m *Manifeste, noms *[]string, c map[string][]byte) {
			m.Entrees = append(m.Entrees, Entree{Chemin: chemin, Taille: 1, SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"})
			*noms = append(*noms, chemin)
			c[chemin] = []byte("x")
		})
		if _, err := Restaurer(context.Background(), d.Cfg, hostile, "", true, instantRestauration); err == nil {
			t.Errorf("%q : archive acceptée", chemin)
		}
		rienTouche(t, d.Cfg.Donnees, avant)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(d.Cfg.Donnees), "evade")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fichier écrit hors du dossier de données")
	}
}

// TestRestaurationHubEnMarche : le hub tient son verrou, la restauration
// est refusée.
func TestRestaurationHubEnMarche(t *testing.T) {
	d, archive := sauvegarder(t)
	liberer, err := VerrouillerHub(d.Cfg.Donnees)
	if err != nil {
		t.Fatal(err)
	}
	defer liberer()
	avant := etat(t, d.Cfg.Donnees)
	if _, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration); !errors.Is(err, ErrHubEnMarche) {
		t.Fatalf("erreur %v, ErrHubEnMarche attendue", err)
	}
	rienTouche(t, d.Cfg.Donnees, avant)
}

// TestDeuxRestaurations : deux restaurations dans la même seconde gardent
// chacune leur état mis de côté.
func TestDeuxRestaurations(t *testing.T) {
	d, archive := sauvegarder(t)
	d.DB.Close()
	r1, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Restaurer(context.Background(), d.Cfg, archive, "", true, instantRestauration)
	if err != nil {
		t.Fatal(err)
	}
	if r1.AncienEtat == r2.AncienEtat {
		t.Fatalf("même dossier mis de côté : %s", r1.AncienEtat)
	}
	if _, err := os.Stat(filepath.Join(r2.AncienEtat, filepath.Base(r1.AncienEtat))); err == nil {
		t.Fatal("le premier état mis de côté a été déplacé dans le second")
	}
}
