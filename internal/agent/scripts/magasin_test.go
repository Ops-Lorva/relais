package scripts

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// archive rend un .zip de fichiers (nom → contenu) ; les .sh sont
// exécutables.
func archive(t *testing.T, fichiers map[string]string) []byte {
	t.Helper()
	noms := make([]string, 0, len(fichiers))
	for n := range fichiers {
		noms = append(noms, n)
	}
	sort.Strings(noms)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range noms {
		h := &zip.FileHeader{Name: n, Method: zip.Deflate, Modified: time.Unix(0, 0)}
		h.SetMode(0o644)
		if strings.HasSuffix(n, ".sh") {
			h.SetMode(0o755)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(fichiers[n]))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// archiveDe rend le .zip du dossier testdata/<nom>, sous un dossier
// racine <nom>/, et le contenu de run.sh remplacé par corps s'il est
// donné.
func archiveDe(t *testing.T, nom, corps string) []byte {
	t.Helper()
	f := map[string]string{}
	racine := filepath.Join("testdata", nom)
	err := filepath.WalkDir(racine, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(racine, p)
		f[nom+"/"+filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if corps != "" {
		f[nom+"/run.sh"] = corps
	}
	return archive(t, f)
}

// publie rend la description signée par k d'une archive.
func publie(k cleTest, slug, version string, zip []byte, public string) agentproto.ScriptPublie {
	h := sha256.Sum256(zip)
	return agentproto.ScriptPublie{Slug: slug, Version: version, SHA256: hex.EncodeToString(h[:]), CleID: k.id,
		Signature: signature.Signer(k.priv, signature.ChargeScript(slug, version, h[:])), Public: public, Taille: int64(len(zip))}
}

func magasinTest(t *testing.T) (*magasin, cleTest) {
	t.Helper()
	dossier := t.TempDir()
	c := chargerTest(t, dossier)
	k := nouvelleCle(t)
	c.recevoir(k.annonce(nil), time.Unix(1, 0))
	return &magasin{dossier: dossier, conf: c}, k
}

// TestScriptAltere : une archive modifiée d'un octet, signée pour un autre
// script, par une clé hors confiance ou avec une charge d'un autre type
// est refusée ; une archive gardée puis modifiée sur le disque aussi.
func TestScriptAltere(t *testing.T) {
	g, k := magasinTest(t)
	z := archiveDe(t, "etapes", "")
	bon := publie(k, "etapes", "1.0.0", z, "client")

	altere := append([]byte(nil), z...)
	altere[len(altere)/2] ^= 1
	autre := nouvelleCle(t)
	h := sha256.Sum256(z)
	croisee := bon
	croisee.Signature = signature.Signer(k.priv, signature.ChargeAgent("etapes", "1.0.0", h[:]))
	for nom, c := range map[string]struct {
		p   agentproto.ScriptPublie
		zip []byte
	}{
		"octet changé":         {bon, altere},
		"autre script":         {publie(k, "autre", "1.0.0", z, "client"), z},
		"clé hors confiance":   {publie(autre, "etapes", "1.0.0", z, "client"), z},
		"charge d'agent":       {croisee, z},
		"version changée":      {func() agentproto.ScriptPublie { p := bon; p.Version = "1.0.1"; return p }(), z},
		"slug avec ..":         {publie(k, "..", "1.0.0", z, "client"), z},
		"signature tronquée":   {func() agentproto.ScriptPublie { p := bon; p.Signature = p.Signature[:20]; return p }(), z},
		"taille fausse":        {func() agentproto.ScriptPublie { p := bon; p.Taille++; return p }(), z},
		"empreinte majuscules": {func() agentproto.ScriptPublie { p := bon; p.SHA256 = strings.ToUpper(p.SHA256); return p }(), z},
	} {
		if nom == "autre script" {
			c.p.Slug = "etapes"
		}
		if err := g.ajouterPublie(c.p, c.zip); !errors.Is(err, ErrSignature) {
			t.Errorf("%s : %v", nom, err)
		}
	}
	if _, err := g.publie("etapes", "1.0.0"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("refusé puis cherché : %v", err)
	}

	if err := g.ajouterPublie(bon, z); err != nil {
		t.Fatal(err)
	}
	e, err := g.publie("etapes", "1.0.0")
	if err != nil || e.Script.Nom != "Étapes de test" || e.Script.Public != "client" || e.Script.Local {
		t.Fatalf("gardé : %+v %v", e.Script, err)
	}
	// Modifiée sur le disque après coup : refusée au lancement.
	chemin := filepath.Join(g.dossier, dossierMagasin, "etapes", "1.0.0", "script.zip")
	if err := os.WriteFile(chemin, altere, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.publie("etapes", "1.0.0"); !errors.Is(err, ErrSignature) {
		t.Fatalf("modifiée sur le disque : %v", err)
	}
}

// TestArchiveInvalide : chemins hors du script, manifeste absent ou
// faux, exécutable absent.
func TestArchiveInvalide(t *testing.T) {
	manif := "nom: X\npublic: technicien\nexecutable: run.sh\n"
	for nom, f := range map[string]map[string]string{
		"chemin ..":         {"relais.yaml": manif, "run.sh": "", "../x": ""},
		"chemin absolu":     {"relais.yaml": manif, "run.sh": "", "/etc/x": ""},
		"sans manifeste":    {"run.sh": ""},
		"manifeste faux":    {"relais.yaml": "nom: X\npublic: tous\nexecutable: run.sh\n", "run.sh": ""},
		"exécutable absent": {"relais.yaml": manif},
		"deux racines":      {"a/relais.yaml": manif, "b/run.sh": ""},
	} {
		if _, _, err := lireArchive(archive(t, f)); !errors.Is(err, ErrArchive) {
			t.Errorf("%s : %v", nom, err)
		}
	}
	if _, _, err := lireArchive([]byte("PK pas un zip")); !errors.Is(err, ErrArchive) {
		t.Errorf("pas un zip : %v", err)
	}
	racine, m, err := lireArchive(archive(t, map[string]string{"s/relais.yaml": manif, "s/run.sh": "#!/bin/sh\n"}))
	if err != nil || racine != "s" || m.Nom != "X" {
		t.Fatalf("archive valide : %q %+v %v", racine, m, err)
	}
}

// TestExecutableParDefaut : sans « executable », run.sh, qui doit être
// dans l'archive.
func TestExecutableParDefaut(t *testing.T) {
	manif := "nom: X\npublic: technicien\n"
	_, m, err := lireArchive(archive(t, map[string]string{"s/relais.yaml": manif, "s/run.sh": "#!/bin/sh\n"}))
	if err != nil || m.Executable != "run.sh" {
		t.Fatalf("archive avec run.sh : %+v %v", m, err)
	}
	_, _, err = lireArchive(archive(t, map[string]string{"s/relais.yaml": manif, "s/go.sh": "#!/bin/sh\n"}))
	if !errors.Is(err, ErrArchive) || !strings.Contains(err.Error(), "run.sh") {
		t.Fatalf("archive sans run.sh : %v", err)
	}
}

// TestExtraire : fichiers extraits sous dest, racine ôtée, exécutable
// marqué, dossiers en 0700.
func TestExtraire(t *testing.T) {
	z := archive(t, map[string]string{"s/relais.yaml": "nom: X\npublic: technicien\nexecutable: bin/go\n", "s/bin/go": "#!/bin/sh\n", "s/lib/a.txt": "a"})
	dest := filepath.Join(t.TempDir(), "script")
	if err := extraire(z, "s", "bin/go", dest); err != nil {
		t.Fatal(err)
	}
	for chemin, mode := range map[string]os.FileMode{"bin/go": 0o700, "lib/a.txt": 0o600, "relais.yaml": 0o600, "lib": fs.ModeDir | 0o700} {
		st, err := os.Stat(filepath.Join(dest, chemin))
		if err != nil || st.Mode() != mode {
			t.Errorf("%s : %v %v", chemin, st.Mode(), err)
		}
	}
	if err := extraire(z, "s", "bin/go", dest); err == nil {
		t.Error("extraction par-dessus un dossier existant")
	}
}

// TestScriptLocalTechnicienSeul : un script déposé sur le boîtier est
// toujours « technicien », non signé, et absent de la liste du mode
// client ; un second dépôt de la même version garde l'ancien sous un
// autre nom.
func TestScriptLocalTechnicienSeul(t *testing.T) {
	g, _ := magasinTest(t)
	z := archiveDe(t, "etapes", "")
	s, err := g.deposerLocal("lea", bytes.NewReader(z))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Local || s.Public != "technicien" || s.Slug != "etapes" || s.Version != "1.0.0" {
		t.Fatalf("script local : %+v", s)
	}
	if l := g.lister(true); len(l) != 1 || !l[0].Local {
		t.Fatalf("liste technicien : %+v", l)
	}
	if l := g.lister(false); len(l) != 0 {
		t.Fatalf("liste client : %+v", l)
	}
	if _, err := g.deposerLocal("lea", bytes.NewReader(z)); err != nil {
		t.Fatal(err)
	}
	vieux, _ := filepath.Glob(filepath.Join(g.dossier, dossierLocaux, "etapes", "1.0.0.remplace-*"))
	if len(vieux) != 1 {
		t.Fatalf("ancien dépôt : %v", vieux)
	}
	if _, err := g.deposerLocal("lea", strings.NewReader("pas un zip")); !errors.Is(err, ErrArchive) {
		t.Fatalf("dépôt invalide : %v", err)
	}
}

// TestListePubliee : seule la liste reçue du hub est visible ; un script
// téléchargé à la demande est gardé sans être listé ; le mode client ne
// voit ni scripts technicien ni scripts à paramètre sensible.
func TestListePubliee(t *testing.T) {
	g, k := magasinTest(t)
	client := archiveDe(t, "etapes", "")
	sensible := archive(t, map[string]string{"relais.yaml": "nom: Sensible\npublic: client\nexecutable: run.sh\nparametres:\n  - id: mdp\n    type: mot_de_passe\n", "run.sh": "#!/bin/sh\n"})
	tech := archive(t, map[string]string{"relais.yaml": "nom: Tech\npublic: technicien\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\n"})
	cache := archive(t, map[string]string{"relais.yaml": "nom: Cache\npublic: client\nexecutable: run.sh\n", "run.sh": "#!/bin/sh\n"})
	liste := []agentproto.ScriptPublie{publie(k, "etapes", "1.0.0", client, "client"), publie(k, "sensible", "1.0.0", sensible, "client"), publie(k, "tech", "2.0.0", tech, "technicien")}
	for i, z := range [][]byte{client, sensible, tech} {
		if err := g.ajouterPublie(liste[i], z); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.ajouterPublie(publie(k, "cache", "1.0.0", cache, "client"), cache); err != nil {
		t.Fatal(err)
	}
	if err := g.fixerListe(agentproto.Scripts{Version: 3, Liste: liste}); err != nil {
		t.Fatal(err)
	}
	noms := func(l []Script) string {
		var n []string
		for _, s := range l {
			n = append(n, s.Slug)
		}
		return strings.Join(n, ",")
	}
	if n := noms(g.lister(true)); n != "etapes,sensible,tech" {
		t.Fatalf("technicien : %s", n)
	}
	if n := noms(g.lister(false)); n != "etapes" {
		t.Fatalf("client : %s", n)
	}
	// Relue après redémarrage.
	g2 := &magasin{dossier: g.dossier, conf: g.conf}
	if n := noms(g2.lister(true)); n != "etapes,sensible,tech" {
		t.Fatalf("relue : %s", n)
	}
	if v := g2.versionListe(); v != 3 {
		t.Fatalf("version %d", v)
	}
}
