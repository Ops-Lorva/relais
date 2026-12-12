package sauvegardes

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/store"
)

var instantRotation = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

// nouvelleCleTest is the master key the tests rotate to.
var nouvelleCleTest = []byte("relais-nouvelle-cle-32-octets-ok")

// hubARoter returns a populated hub, database closed (hub stopped): a
// witness, sealed settings, a publishing key, encrypted files (one of them
// several blocks long, one already truncated), files in clear, a file of
// another key and the master key file inside the data folder.
func hubARoter(t *testing.T) (app.Config, map[string][]byte) {
	t.Helper()
	d := nouveauHub(t)
	peupler(t, d)
	ctx := context.Background()
	temoin, err := d.Cles.Temoin()
	if err != nil {
		t.Fatal(err)
	}
	wifi, _ := d.Cles.Sceller([]byte("wifi-secret"))
	for q, args := range map[string][]any{
		`INSERT INTO meta (cle, valeur) VALUES ('temoin', ?)`:                            {temoin},
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('smtp.password', ?, 1)`:     {wifi},
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('nom', 'RLV1 en clair', 0)`: nil,
	} {
		if _, err := d.DB.Exec(q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	if _, err := publication.CreerCle(ctx, d, &app.Utilisateur{ID: 1, Nom: "Léa"}); err != nil {
		t.Fatal(err)
	}
	gros := bytes.Repeat([]byte("0123456789abcdef"), 3*chiffrement.TailleBloc/16+5)
	var buf bytes.Buffer
	w, _ := d.Cles.Ecrivain(&buf)
	w.Write(gros)
	w.Close()
	ecrireBrut(t, d.Cfg.Donnees, "bibliotheque/cd/gros.rlv", buf.Bytes())
	ecrireBrut(t, d.Cfg.Donnees, "sessions/coupee.cast.rlv", buf.Bytes()[:chiffrement.TailleEntete+100])
	autre, _ := chiffrement.NouveauTrousseau(bytes.Repeat([]byte{9}, chiffrement.TailleCle))
	etranger, _ := autre.Sceller([]byte("autre hub"))
	ecrireBrut(t, d.Cfg.Donnees, "sources/autre.rlv", etranger)
	ecrireBrut(t, d.Cfg.Donnees, "oui/oui.csv", []byte("00-00-0C,Cisco\n"))
	cle := filepath.Join(d.Cfg.Donnees, "master.key")
	ecrireBrut(t, d.Cfg.Donnees, "master.key", []byte("ancienne"))
	d.Cfg.FichierCle = cle
	if err := os.Symlink("bibliotheque", filepath.Join(d.Cfg.Donnees, "lien")); err != nil {
		t.Fatal(err)
	}
	d.DB.Close()
	return d.Cfg, map[string][]byte{"gros": gros, "etranger": etranger}
}

func ecrireBrut(t *testing.T, donnees, chemin string, b []byte) {
	t.Helper()
	complet := filepath.Join(donnees, filepath.FromSlash(chemin))
	if err := os.MkdirAll(filepath.Dir(complet), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(complet, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func trousseauDe(t *testing.T, cle []byte) *chiffrement.Trousseau {
	t.Helper()
	tr, err := chiffrement.NouveauTrousseau(cle)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// lireScelle decrypts the file chemin of the data folder with cle.
func lireScelle(t *testing.T, donnees, chemin string, cle []byte) ([]byte, error) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(donnees, filepath.FromSlash(chemin)))
	if err != nil {
		t.Fatal(err)
	}
	return trousseauDe(t, cle).Ouvrir(b)
}

// verifierRotation checks the data folder of cfg is sealed by the new key
// only, the previous state readable by the old one in ancien.
func verifierRotation(t *testing.T, cfg app.Config, ref map[string][]byte, ancien string) {
	t.Helper()
	ctx := context.Background()
	nouveau := trousseauDe(t, nouvelleCleTest)
	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, entreeBase))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var temoin, wifi []byte
	db.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin)
	if err := nouveau.VerifierTemoin(temoin); err != nil {
		t.Fatalf("témoin : %v", err)
	}
	db.QueryRow(`SELECT valeur FROM reglages WHERE cle = 'smtp.password'`).Scan(&wifi)
	if clair, err := nouveau.Ouvrir(wifi); err != nil || string(clair) != "wifi-secret" {
		t.Fatalf("réglage scellé : %q %v", clair, err)
	}
	var nom string
	db.QueryRow(`SELECT valeur FROM reglages WHERE cle = 'nom'`).Scan(&nom)
	if nom != "RLV1 en clair" {
		t.Fatalf("valeur en clair touchée : %q", nom)
	}
	tx, _ := db.BeginTx(ctx, nil)
	if n, err := publication.VerifierCles(ctx, tx, nouveau); err != nil || n != 1 {
		t.Fatalf("clé de publication : %d %v", n, err)
	}
	tx.Rollback()
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.master_key_rotated' AND detail = ?`, filepath.Base(ancien)).Scan(&n)
	if n != 1 {
		t.Fatalf("%d ligne(s) de journal", n)
	}
	if clair, err := lireScelle(t, cfg.Donnees, "bibliotheque/cd/gros.rlv", nouvelleCleTest); err != nil || !bytes.Equal(clair, ref["gros"]) {
		t.Fatalf("gros fichier : %v", err)
	}
	if clair, err := lireScelle(t, cfg.Donnees, "sessions/1.cast.rlv", nouvelleCleTest); err != nil || string(clair) != "show version" {
		t.Fatalf("enregistrement : %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg.Donnees, "sources", "autre.rlv")); !bytes.Equal(b, ref["etranger"]) {
		t.Fatal("fichier d'une autre clé modifié")
	}
	if b, _ := os.ReadFile(filepath.Join(cfg.Donnees, "oui", "oui.csv")); string(b) != "00-00-0C,Cisco\n" {
		t.Fatal("fichier en clair modifié")
	}
	if b, _ := os.ReadFile(cfg.FichierCle); string(b) != "ancienne" {
		t.Fatal("fichier de clé déplacé ou modifié")
	}
	if cible, err := os.Readlink(filepath.Join(cfg.Donnees, "lien")); err != nil || cible != "bibliotheque" {
		t.Fatalf("lien : %q %v", cible, err)
	}
	// The previous state, kept aside, still opens with the old key.
	if clair, err := lireScelle(t, ancien, "sessions/1.cast.rlv", cfg.Cle); err != nil || string(clair) != "show version" {
		t.Fatalf("état précédent : %v", err)
	}
	if _, err := os.Stat(filepath.Join(ancien, entreeBase)); err != nil {
		t.Fatalf("base précédente : %v", err)
	}
	for _, nom := range []string{RotationMarker} {
		if _, err := os.Stat(filepath.Join(cfg.Donnees, nom)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s restant", nom)
		}
	}
	entrees, _ := os.ReadDir(cfg.Donnees)
	for _, e := range entrees {
		if strings.HasPrefix(e.Name(), prefixeCopieRotation) {
			t.Fatalf("copie de travail restante : %s", e.Name())
		}
	}
	if err := CheckRotation(cfg.Donnees); err != nil {
		t.Fatal(err)
	}
}

// TestRotationCleMaitresse: every value and file sealed by the old key is
// re-sealed by the new one, read back, the previous state kept aside;
// files in clear, of another key, the key file and links are untouched.
func TestRotationCleMaitresse(t *testing.T) {
	cfg, ref := hubARoter(t)
	r, err := RotateMasterKey(context.Background(), cfg, nouvelleCleTest, nil, instantRotation)
	if err != nil {
		t.Fatal(err)
	}
	if r.Values["reglages.valeur"] != 1 || r.Values["meta.valeur"] != 1 || r.PublishingKeys != 1 {
		t.Fatalf("valeurs : %v, clés %d", r.Values, r.PublishingKeys)
	}
	// peupler's 7 sealed files (its avant-restauration- one is not
	// carried) + gros + coupee.
	if r.Files != 9 || r.Copied != 2 || len(r.OtherKey) != 1 || r.OtherKey[0] != "sources/autre.rlv" {
		t.Fatalf("fichiers : %d réemballés, %d copiés, autres %v", r.Files, r.Copied, r.OtherKey)
	}
	if len(r.Unreadable) != 1 || r.Unreadable[0] != "sessions/coupee.cast.rlv" {
		t.Fatalf("illisibles : %v", r.Unreadable)
	}
	if !strings.HasPrefix(filepath.Base(r.PreviousState), prefixeAvantRotation) {
		t.Fatalf("état précédent : %s", r.PreviousState)
	}
	verifierRotation(t, cfg, ref, r.PreviousState)
	// A previous restore's state stays where it was.
	if _, err := os.Stat(filepath.Join(cfg.Donnees, "avant-restauration-2026.12.01_10.00.00", "relais.db")); err != nil {
		t.Fatal(err)
	}
	// Done: run again, it says so and changes nothing.
	if _, err := RotateMasterKey(context.Background(), cfg, nouvelleCleTest, nil, instantRotation.Add(time.Minute)); !errors.Is(err, ErrAlreadyRotated) {
		t.Fatalf("seconde fois : %v", err)
	}
}

// TestRotationRefus: hub running, same key, wrong current key: nothing
// changes.
func TestRotationRefus(t *testing.T) {
	cfg, _ := hubARoter(t)
	avant := etat(t, cfg.Donnees)
	liberer, err := VerrouillerHub(cfg.Donnees)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RotateMasterKey(context.Background(), cfg, nouvelleCleTest, nil, instantRotation); !errors.Is(err, ErrHubEnMarche) {
		t.Fatalf("hub en marche : %v", err)
	}
	liberer()
	if _, err := RotateMasterKey(context.Background(), cfg, cfg.Cle, nil, instantRotation); !errors.Is(err, ErrSameKey) {
		t.Fatalf("même clé : %v", err)
	}
	faux := cfg
	faux.Cle = bytes.Repeat([]byte{1}, chiffrement.TailleCle)
	if _, err := RotateMasterKey(context.Background(), faux, nouvelleCleTest, nil, instantRotation); err == nil {
		t.Fatal("clé actuelle fausse acceptée")
	}
	if apres := etat(t, cfg.Donnees); strings.Join(apres, ",") != strings.Join(avant, ",") {
		t.Fatalf("dossier changé :\n%v\n%v", avant, apres)
	}
}

// TestRotationReprise: a rotation killed after any step that changes the
// data folder blocks the hub and the restores, and finishes when run
// again with the same keys; a different new key is refused.
func TestRotationReprise(t *testing.T) {
	for _, etape := range []string{stepMarker, stepSetAside, stepInstalled} {
		t.Run(etape, func(t *testing.T) {
			cfg, ref := hubARoter(t)
			crash := errors.New("crash")
			afterRotationStep = func(s string) error {
				if s == etape {
					return crash
				}
				return nil
			}
			t.Cleanup(func() { afterRotationStep = func(string) error { return nil } })
			if _, err := RotateMasterKey(context.Background(), cfg, nouvelleCleTest, nil, instantRotation); !errors.Is(err, crash) {
				t.Fatalf("crash : %v", err)
			}
			afterRotationStep = func(string) error { return nil }
			if err := CheckRotation(cfg.Donnees); !errors.Is(err, ErrRotationInterrupted) || !strings.Contains(err.Error(), "rotate-key") {
				t.Fatalf("hub non bloqué : %v", err)
			}
			if _, err := Restaurer(context.Background(), cfg, "inexistante.zip", "", true, instantRotation); !errors.Is(err, ErrRotationInterrupted) {
				t.Fatalf("restauration : %v", err)
			}
			if _, err := RotateMasterKey(context.Background(), cfg, bytes.Repeat([]byte{3}, chiffrement.TailleCle), nil, instantRotation); !errors.Is(err, ErrRotationInterrupted) {
				t.Fatalf("autre nouvelle clé : %v", err)
			}
			r, err := RotateMasterKey(context.Background(), cfg, nouvelleCleTest, nil, instantRotation.Add(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			if !r.Resumed {
				t.Fatal("reprise non signalée")
			}
			verifierRotation(t, cfg, ref, r.PreviousState)
		})
	}
}

// TestRotationHorsSauvegardes: the state set aside by a rotation is
// neither archived nor set aside again by a restore.
func TestRotationHorsSauvegardes(t *testing.T) {
	if !exclu(prefixeAvantRotation+"2026.12.12_10.00.00", true) {
		t.Fatal("état précédent archivé")
	}
	d := nouveauHub(t)
	ecrireBrut(t, d.Cfg.Donnees, prefixeAvantRotation+"x/relais.db", []byte("x"))
	l, err := enPlace(d.Cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, nom := range l {
		if strings.HasPrefix(nom, prefixeAvantRotation) {
			t.Fatalf("restauration : %v", l)
		}
	}
}
