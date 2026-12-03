package sauvegardes

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

// nouveauHub rend un hub de test disposé comme en production : base
// relais.db dans le dossier de données, dossier de sauvegarde à part.
func nouveauHub(t *testing.T) *app.Deps {
	t.Helper()
	donnees := t.TempDir()
	db, err := store.Ouvrir(context.Background(), filepath.Join(donnees, "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cles, err := chiffrement.NouveauTrousseau(apptest.CleTest)
	if err != nil {
		t.Fatal(err)
	}
	return &app.Deps{
		DB:         db,
		Cles:       cles,
		Evenements: evenements.NouveauBus(),
		Cfg: app.Config{
			Donnees:     donnees,
			Sauvegardes: t.TempDir(),
			SourceCle:   "env",
			Cle:         apptest.CleTest,
		},
	}
}

// ecrire pose un fichier chiffré dans le dossier de données.
func ecrire(t *testing.T, d *app.Deps, chemin, clair string) {
	t.Helper()
	complet := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))
	if err := os.MkdirAll(filepath.Dir(complet), 0o700); err != nil {
		t.Fatal(err)
	}
	scelle, err := d.Cles.Sceller([]byte(clair))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(complet, scelle, 0o600); err != nil {
		t.Fatal(err)
	}
}

// peupler remplit le hub : un admin, des lignes, des fichiers de
// bibliothèque, d'enregistrement et de sources, et des fichiers
// temporaires qui ne doivent pas partir dans l'archive.
func peupler(t *testing.T, d *app.Deps) {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'lea@example.test', 'Léa', 'admin', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO sites (nom, cree_le) VALUES ('Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	ecrire(t, d, "bibliotheque/ab/fichier.rlv", "image IOS")
	ecrire(t, d, "sessions/1.cast.rlv", "show version")
	ecrire(t, d, "sources/1/element.rlv", "script de source")
	ecrire(t, d, "sources/extraits/1/20261203-rev/relais.yaml", "extraction")
	ecrire(t, d, "sources/travail/1-123/x", "en cours")
	ecrire(t, d, "tmp/envoi-1", "envoi en cours")
	ecrire(t, d, "scripts/.import-1", "import en cours")
	ecrire(t, d, "avant-restauration-2026.12.01_10.00.00/relais.db", "ancien état")
}

// lireArchive rend les entrées d'une archive en clair, dans l'ordre.
func lireArchive(t *testing.T, chemin string) ([]string, map[string][]byte) {
	t.Helper()
	z, err := zip.OpenReader(chemin)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var noms []string
	contenus := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		noms = append(noms, f.Name)
		contenus[f.Name] = b
	}
	return noms, contenus
}

func manifesteDe(t *testing.T, contenus map[string][]byte) Manifeste {
	t.Helper()
	var m Manifeste
	if err := json.Unmarshal(contenus["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestArchiveComplete : base et fichiers de données sont dans l'archive,
// au manifeste, sommes justes ; les fichiers temporaires, les extractions
// des sources et les anciens états n'y sont pas.
func TestArchiveComplete(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	a, err := Creer(context.Background(), d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.Nom, "relais_backup_v") || !strings.HasSuffix(a.Nom, ".zip") || a.Taille == 0 {
		t.Fatalf("archive %+v", a)
	}
	noms, contenus := lireArchive(t, filepath.Join(d.Cfg.Sauvegardes, a.Nom))
	if noms[0] != "manifest.json" {
		t.Fatalf("première entrée %q", noms[0])
	}
	m := manifesteDe(t, contenus)
	if m.Marqueur != Marqueur || m.Format != FormatVersion || m.VersionHub != app.Version || len(m.Migrations) == 0 || m.EmpreinteCle == "" {
		t.Fatalf("manifeste %+v", m)
	}
	au := map[string]bool{}
	for _, e := range m.Entrees {
		au[e.Chemin] = true
		b, ok := contenus[e.Chemin]
		if !ok {
			t.Errorf("%s au manifeste, absente de l'archive", e.Chemin)
			continue
		}
		s := sha256.Sum256(b)
		if int64(len(b)) != e.Taille || hex.EncodeToString(s[:]) != e.SHA256 {
			t.Errorf("%s : taille ou somme fausse", e.Chemin)
		}
	}
	for _, veut := range []string{"relais.db", "data/bibliotheque/ab/fichier.rlv", "data/sessions/1.cast.rlv", "data/sources/1/element.rlv"} {
		if !au[veut] {
			t.Errorf("%s absente du manifeste", veut)
		}
	}
	for _, nom := range noms {
		if nom == "manifest.json" {
			continue
		}
		if !au[nom] {
			t.Errorf("%s dans l'archive, hors manifeste", nom)
		}
		for _, exclu := range []string{"extraits", "travail", "tmp/", ".import", "avant-restauration", "relais.db-"} {
			if strings.Contains(nom, exclu) {
				t.Errorf("%s ne devait pas être sauvegardé", nom)
			}
		}
	}

	db := ouvrirCopie(t, contenus["relais.db"])
	var ok string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check : %q, %v", ok, err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sites WHERE nom = 'Clinique Nord'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("site : %d, %v", n, err)
	}
	if action := derniereAction(t, d); action != "journal.backup_created" {
		t.Fatalf("journal : %q", action)
	}
}

// ouvrirCopie ouvre une copie de la base sauvegardée.
func ouvrirCopie(t *testing.T, b []byte) *sql.DB {
	t.Helper()
	chemin := filepath.Join(t.TempDir(), "copie.db")
	if err := os.WriteFile(chemin, b, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func derniereAction(t *testing.T, d *app.Deps) string {
	t.Helper()
	var action string
	if err := d.DB.QueryRow(`SELECT action FROM journal ORDER BY id DESC LIMIT 1`).Scan(&action); err != nil {
		t.Fatal(err)
	}
	return action
}

// TestArchiveSansCle : ni la clé maîtresse, ni son fichier posé dans le
// dossier de données, ni aucun de ses octets en clair dans l'archive.
func TestArchiveSansCle(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	b64 := base64.StdEncoding.EncodeToString(apptest.CleTest)
	d.Cfg.FichierCle = filepath.Join(d.Cfg.Donnees, "cle-maitresse")
	d.Cfg.SourceCle = "fichier"
	if err := os.WriteFile(d.Cfg.FichierCle, []byte(b64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Creer(context.Background(), d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	chemin := filepath.Join(d.Cfg.Sauvegardes, a.Nom)
	brut, err := os.ReadFile(chemin)
	if err != nil {
		t.Fatal(err)
	}
	_, contenus := lireArchive(t, chemin)
	contenus["(archive brute)"] = brut
	for nom, b := range contenus {
		if strings.Contains(nom, "cle-maitresse") {
			t.Errorf("fichier de clé sauvegardé : %s", nom)
		}
		if bytes.Contains(b, apptest.CleTest) || bytes.Contains(b, []byte(b64)) {
			t.Errorf("%s contient la clé maîtresse", nom)
		}
	}
}

// TestEcritureConcurrente : des écritures pendant la sauvegarde ne
// rendent pas la copie incohérente.
func TestEcritureConcurrente(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	for i := range 2000 {
		if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur, action, detail) VALUES (?, 'test', 'x', ?)`, i, strings.Repeat("x", 200)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, arreter := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ctx.Err() == nil; i++ {
			d.DB.Exec(`INSERT INTO journal (quand, acteur, action, detail) VALUES (?, 'test', 'y', 'concurrent')`, i)
		}
	}()
	a, err := Creer(context.Background(), d, Systeme)
	arreter()
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	_, contenus := lireArchive(t, filepath.Join(d.Cfg.Sauvegardes, a.Nom))
	db := ouvrirCopie(t, contenus["relais.db"])
	var ok string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity_check : %q, %v", ok, err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'x'`).Scan(&n); err != nil || n != 2000 {
		t.Fatalf("lignes : %d, %v", n, err)
	}
}

// TestArchiveIncomplete : une archive dont l'écriture échoue est laissée
// sous le nom .zip.incomplet, jamais sous un nom d'archive valide, et
// l'échec est journalisé et publié.
func TestArchiveIncomplete(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	recus := make(chan evenements.Evenement, 4)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	avant := avantEcriture
	t.Cleanup(func() { avantEcriture = avant })
	avantEcriture = func() {
		// Le fichier change entre la prise des sommes et l'écriture.
		os.WriteFile(filepath.Join(d.Cfg.Donnees, "sessions", "1.cast.rlv"), []byte("court"), 0o600)
	}
	if _, err := Creer(context.Background(), d, Systeme); err == nil {
		t.Fatal("sauvegarde réussie malgré un fichier changé")
	}
	l, err := Lister(d.Cfg.Sauvegardes)
	if err != nil || len(l) != 0 {
		t.Fatalf("archives valides : %v, %v", l, err)
	}
	incompletes, _ := filepath.Glob(filepath.Join(d.Cfg.Sauvegardes, "relais_backup_v*.zip.incomplet"))
	if len(incompletes) != 1 {
		t.Fatalf("archives incomplètes : %v", incompletes)
	}
	if action := derniereAction(t, d); action != "journal.backup_failed" {
		t.Fatalf("journal : %q", action)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.HubSauvegardeEchec || e.Detail["erreur"] == "" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("échec non publié")
	}
}

// TestSauvegardeEnCours : une seconde sauvegarde pendant la première est
// refusée, sans échec journalisé.
func TestSauvegardeEnCours(t *testing.T) {
	d := nouveauHub(t)
	liberer, err := verrouiller(filepath.Join(d.Cfg.Sauvegardes, fichierVerrou))
	if err != nil {
		t.Fatal(err)
	}
	defer liberer()
	if _, err := Creer(context.Background(), d, Systeme); !errors.Is(err, ErrEnCours) {
		t.Fatalf("erreur %v, ErrEnCours attendue", err)
	}
}
