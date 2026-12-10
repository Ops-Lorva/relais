package aide

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fichiersSous returns the files (not folders) under dir, relative paths.
func fichiersSous(t *testing.T, dir string) []string {
	t.Helper()
	var l []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			r, _ := filepath.Rel(dir, p)
			l = append(l, r)
		}
		return nil
	})
	return l
}

// TestDepotSupprimeApresRemontee: a drop accepted by the hub (typed or
// not) does not stay on the box, nor does its execution folder.
func TestDepotSupprimeApresRemontee(t *testing.T) {
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	defer srv.Close()
	dossier := t.TempDir()
	svc := Nouveau(Composants{Dossier: dossier})
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	x := Execution{ID: "x-1", Destination: "dossier:12"}
	if _, code, msg := appeler(svc, x, "deposer", Requete{Args: []string{"sw.cfg"}, Type: "running", Taille: 5}, []byte("enabl")); code != 0 {
		t.Fatalf("code %d : %s", code, msg)
	}
	if _, code, msg := appeler(svc, x, "deposer", Requete{Args: []string{"rapport.md"}, Taille: 3}, []byte("abc")); code != 0 {
		t.Fatalf("code %d : %s", code, msg)
	}
	if h.nombre() != 2 {
		t.Fatalf("%d dépôts", h.nombre())
	}
	if l := fichiersSous(t, filepath.Join(dossier, DossierDepots)); len(l) != 0 {
		t.Fatalf("restent sur le boîtier : %v", l)
	}
	if _, err := os.Lstat(filepath.Join(dossier, DossierDepots, "x-1")); !os.IsNotExist(err) {
		t.Fatalf("dossier d'exécution resté : %v", err)
	}
}

// TestDepotHorsLigneSupprimeALaReprise: kept while offline, the drop
// leaves the box once uploaded.
func TestDepotHorsLigneSupprimeALaReprise(t *testing.T) {
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	defer srv.Close()
	dossier := t.TempDir()
	svc := Nouveau(Composants{Dossier: dossier})
	if _, code, _ := appeler(svc, Execution{ID: "x-2"}, "deposer", Requete{Args: []string{"a.txt"}, Type: "startup", Taille: 3}, []byte("abc")); code != 0 {
		t.Fatalf("hors ligne : %d", code)
	}
	if _, err := os.Stat(filepath.Join(dossier, DossierDepots, "x-2", "a.txt")); err != nil {
		t.Fatalf("en attente : %v", err)
	}
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	svc.reprendre()
	if h.nombre() != 1 {
		t.Fatalf("%d dépôts", h.nombre())
	}
	if l := fichiersSous(t, filepath.Join(dossier, DossierDepots)); len(l) != 0 {
		t.Fatalf("restent sur le boîtier : %v", l)
	}
}

// TestDepotRefuseGarde24h: a refused drop stays for on-site diagnosis,
// counted from the refusal, then goes with its folder.
func TestDepotRefuseGarde24h(t *testing.T) {
	h := &fauxHub{code: http.StatusConflict}
	srv := httptest.NewServer(h)
	defer srv.Close()
	dossier := t.TempDir()
	svc := Nouveau(Composants{Dossier: dossier})
	// Kept offline for a long time, refused on resumption: retention starts
	// from the refusal.
	x := Execution{ID: "x-3"}
	if _, code, _ := appeler(svc, x, "deposer", Requete{Args: []string{"a.txt"}, Type: "running", Taille: 3}, []byte("abc")); code != 0 {
		t.Fatalf("hors ligne : %d", code)
	}
	vieux := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(filepath.Join(dossier, DossierDepots, "x-3", "a.txt"), vieux, vieux)
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	svc.reprendre()
	refuse := filepath.Join(dossier, DossierDepots, "x-3", dossierRefuses, "a.txt")
	svc.purger(time.Now().Add(GardeDepotRefuse - time.Hour))
	if _, err := os.Stat(refuse); err != nil {
		t.Fatalf("refus purgé avant sa garde : %v", err)
	}
	svc.purger(time.Now().Add(GardeDepotRefuse + time.Minute))
	if l := fichiersSous(t, filepath.Join(dossier, DossierDepots)); len(l) != 0 {
		t.Fatalf("restent après la garde : %v", l)
	}
	if _, err := os.Lstat(filepath.Join(dossier, DossierDepots, "x-3")); !os.IsNotExist(err) {
		t.Fatalf("dossier d'exécution resté : %v", err)
	}
}

// TestPurgeDepots: a pending drop survives the purge whatever its age;
// the old .envoyes/ go, the interrupted receptions older than 24 h too;
// no link is followed, nothing outside DossierDepots is touched.
func TestPurgeDepots(t *testing.T) {
	dossier := t.TempDir()
	racine := filepath.Join(dossier, DossierDepots)
	dehors := t.TempDir()
	ecrire := func(p, contenu string, quand time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contenu), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, quand, quand)
	}
	maintenant := time.Now()
	tresVieux := maintenant.Add(-10 * 365 * 24 * time.Hour)
	// Pending for ten years, typed, and another without a destination.
	ecrire(filepath.Join(racine, "ancienne", fichierDestination), "site", tresVieux)
	ecrire(filepath.Join(racine, "ancienne", "sw.cfg"), "enable secret 5 x", tresVieux)
	ecrire(filepath.Join(racine, "ancienne", prefixeType+"sw.cfg"), "running", tresVieux)
	ecrire(filepath.Join(racine, "ancienne", dossierEnvoyes, "vieux.cfg"), "snmp-server community c", tresVieux)
	ecrire(filepath.Join(racine, "ancienne", dossierEnvoyes, prefixeType+"vieux.cfg"), "running", tresVieux)
	ecrire(filepath.Join(racine, "seul", "attente.txt"), "abc", tresVieux)
	// Previous versions: sent ones kept, interrupted reception.
	ecrire(filepath.Join(racine, "envoyee", fichierDestination), "site", tresVieux)
	ecrire(filepath.Join(racine, "envoyee", dossierEnvoyes, "a.cfg"), "secret", maintenant)
	ecrire(filepath.Join(racine, "envoyee", prefixeRecu+"b.cfg"), "secr", tresVieux)
	// Reception in progress: kept.
	ecrire(filepath.Join(racine, "en-cours", fichierDestination), "site", maintenant)
	ecrire(filepath.Join(racine, "en-cours", prefixeRecu+"c.cfg"), "se", maintenant)
	// Links: to a file, an .envoyes folder, an execution folder, all outside
	// DossierDepots.
	ecrire(filepath.Join(dehors, "cible.txt"), "à garder", tresVieux)
	ecrire(filepath.Join(dehors, "envoyes", "x.cfg"), "à garder", tresVieux)
	ecrire(filepath.Join(dehors, "execution", dossierEnvoyes, "y.cfg"), "à garder", tresVieux)
	ecrire(filepath.Join(dehors, "execution", fichierDestination), "à garder", tresVieux)
	os.MkdirAll(filepath.Join(racine, "liens", dossierRefuses), 0o700)
	os.Symlink(filepath.Join(dehors, "cible.txt"), filepath.Join(racine, "liens", dossierRefuses, "lien.cfg"))
	os.Symlink(filepath.Join(dehors, "envoyes"), filepath.Join(racine, "liens", dossierEnvoyes))
	os.Symlink(filepath.Join(dehors, "execution"), filepath.Join(racine, "lien-execution"))
	// Invalid execution name: not touched.
	ecrire(filepath.Join(racine, "Invalide", dossierEnvoyes, "z.cfg"), "z", tresVieux)

	svc := Nouveau(Composants{Dossier: dossier})
	svc.purger(maintenant)

	for _, p := range []string{
		"ancienne/" + fichierDestination, "ancienne/sw.cfg", "ancienne/" + prefixeType + "sw.cfg",
		"seul/attente.txt",
		"en-cours/" + fichierDestination, "en-cours/" + prefixeRecu + "c.cfg",
		"Invalide/" + dossierEnvoyes + "/z.cfg",
	} {
		if _, err := os.Stat(filepath.Join(racine, p)); err != nil {
			t.Errorf("%s purgé : %v", p, err)
		}
	}
	for _, p := range []string{"ancienne/" + dossierEnvoyes, "envoyee"} {
		if _, err := os.Lstat(filepath.Join(racine, p)); !os.IsNotExist(err) {
			t.Errorf("%s resté : %v", p, err)
		}
	}
	for _, p := range []string{"cible.txt", "envoyes/x.cfg", "execution/" + dossierEnvoyes + "/y.cfg", "execution/" + fichierDestination} {
		if b, err := os.ReadFile(filepath.Join(dehors, p)); err != nil || string(b) != "à garder" {
			t.Errorf("hors de DossierDepots, %s touché : %v", p, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(racine, "ancienne", "sw.cfg")); err != nil || string(b) != "enable secret 5 x" {
		t.Fatalf("dépôt en attente altéré : %q %v", b, err)
	}

	// Without a drops folder: nothing, no panic.
	Nouveau(Composants{Dossier: t.TempDir()}).purger(maintenant)
}

// TestDepotInterrompuNeRestePas: a failed reception (size different from
// the announcement) leaves nothing received on the box.
func TestDepotInterrompuNeRestePas(t *testing.T) {
	dossier := t.TempDir()
	svc := Nouveau(Composants{Dossier: dossier})
	if _, code, _ := appeler(svc, Execution{ID: "x-4"}, "deposer", Requete{Args: []string{"b.txt"}, Type: "running", Taille: 5}, []byte("abc")); code != CodeEchec {
		t.Fatalf("taille différente : code %d", code)
	}
	for _, f := range fichiersSous(t, filepath.Join(dossier, DossierDepots)) {
		if f != filepath.Join("x-4", fichierDestination) {
			t.Errorf("resté : %s", f)
		}
	}
}
