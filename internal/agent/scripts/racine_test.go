package scripts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/signature"
)

// racineTest: the agent's state (confiance.json, relais account) and
// root's copy of the keys, in two test folders.
func racineTest(t *testing.T) (dossier, racine string) {
	t.Helper()
	r := t.TempDir()
	dossier, racine = filepath.Join(r, "etat"), filepath.Join(r, "racine")
	if err := os.Mkdir(dossier, 0o700); err != nil {
		t.Fatal(err)
	}
	return dossier, racine
}

// signeePar says whether root's copy verifies a payload signed by k.
func signeePar(racine string, k cleTest) bool {
	charge := []byte("relais-agent-v1\n0.5.1\narm64\n00\n")
	return VerifierSignature(racine, k.id, charge, signature.Signer(k.priv, charge)) == nil
}

// ecrireConfianceBrute rewrites confiance.json as a compromised relais
// account would.
func ecrireConfianceBrute(t *testing.T, dossier string, f fichierCles) {
	t.Helper()
	j, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dossier, fichierConfiance), j, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRacinePremierPassage: empty root copy, the keys of confiance.json
// are taken (trust on first pass), in a folder and a file readable by
// all, written by the owner alone.
func TestRacinePremierPassage(t *testing.T) {
	dossier, racine := racineTest(t)
	a := nouvelleCle(t)
	chargerTest(t, dossier).recevoir(a.annonce(nil), time.Unix(100, 0))
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	if !signeePar(racine, a) {
		t.Fatal("première clé absente de la copie root")
	}
	for _, c := range []struct {
		chemin string
		mode   os.FileMode
	}{{racine, 0o755 | os.ModeDir}, {filepath.Join(racine, fichierConfiance), 0o644}} {
		st, err := os.Lstat(c.chemin)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode() != c.mode {
			t.Errorf("%s : mode %v, %v attendu", c.chemin, st.Mode(), c.mode)
		}
	}
}

// TestRacineIgnoreUneCleReecrite: root's copy holds the hub's key; a
// relais account that rewrites confiance.json with its key ("premiere",
// or rotation without a valid signature, or accepted by a "technicien")
// does not get in.
func TestRacineIgnoreUneCleReecrite(t *testing.T) {
	dossier, racine := racineTest(t)
	a, x := nouvelleCle(t), nouvelleCle(t)
	chargerTest(t, dossier).recevoir(a.annonce(nil), time.Unix(100, 0))
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	for nom, k := range map[string]cleConfiance{
		"premiere":           {ID: x.id, Publique: x.publique, Par: "premiere"},
		"rotation sans sig":  {ID: x.id, Publique: x.publique, Par: "rotation:" + a.id},
		"rotation forgée":    {ID: x.id, Publique: x.publique, Par: "rotation:" + a.id, Signature: signature.Signer(x.priv, signature.ChargeCle(x.id, x.publique))},
		"technicien":         {ID: x.id, Publique: x.publique, Par: "technicien:t1"},
		"id d'une autre clé": {ID: a.id, Publique: x.publique, Par: "premiere"},
	} {
		t.Run(nom, func(t *testing.T) {
			ecrireConfianceBrute(t, dossier, fichierCles{Cles: []cleConfiance{k}})
			if err := SynchroniserRacine(dossier, racine); err != nil {
				t.Fatal(err)
			}
			if signeePar(racine, x) {
				t.Fatal("clé réécrite par relais admise par root")
			}
			if !signeePar(racine, a) {
				t.Fatal("clé du hub perdue")
			}
		})
	}
}

// TestRacineRotation: a key received with a rotation signed by a key
// already in root's copy gets in (relais-cle-v1 payload), and so on along
// a chain.
func TestRacineRotation(t *testing.T) {
	dossier, racine := racineTest(t)
	a, b, c := nouvelleCle(t), nouvelleCle(t), nouvelleCle(t)
	conf := chargerTest(t, dossier)
	conf.recevoir(a.annonce(nil), time.Unix(100, 0))
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	conf.recevoir(b.annonce(&a), time.Unix(200, 0))
	conf.recevoir(c.annonce(&b), time.Unix(300, 0))
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	if !signeePar(racine, b) || !signeePar(racine, c) {
		t.Fatal("rotation signée non reprise par root")
	}
}

// TestRacineAccepterParRoot: a key accepted by a technician on the agent
// side only gets into root's copy through "sudo relais-agent maj
// accepter <empreinte>", full SHA256 fingerprint.
func TestRacineAccepterParRoot(t *testing.T) {
	dossier, racine := racineTest(t)
	a, b := nouvelleCle(t), nouvelleCle(t)
	conf := chargerTest(t, dossier)
	conf.recevoir(a.annonce(nil), time.Unix(100, 0))
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	conf.recevoir(b.annonce(nil), time.Unix(200, 0))
	if err := conf.accepter("t1", Empreinte(b.publique)); err != nil {
		t.Fatal(err)
	}
	if err := SynchroniserRacine(dossier, racine); err != nil {
		t.Fatal(err)
	}
	if signeePar(racine, b) {
		t.Fatal("acceptation par l'agent reprise par root")
	}
	for _, faux := range []string{"", b.id, "SHA256:", Empreinte(nouvelleCle(t).publique)} {
		if _, err := AccepterRacine(dossier, racine, faux, "tech"); !errors.Is(err, ErrInconnu) {
			t.Errorf("empreinte %q : %v, ErrInconnu attendu", faux, err)
		}
	}
	id, err := AccepterRacine(dossier, racine, Empreinte(b.publique), "tech")
	if err != nil || id != b.id {
		t.Fatalf("accepter : %q, %v", id, err)
	}
	if !signeePar(racine, b) || !signeePar(racine, a) {
		t.Fatal("clé acceptée par root absente")
	}
}

// TestRacineDossierOuvert: a root folder writable by others, or a link,
// is refused.
func TestRacineDossierOuvert(t *testing.T) {
	dossier, racine := racineTest(t)
	a := nouvelleCle(t)
	chargerTest(t, dossier).recevoir(a.annonce(nil), time.Unix(100, 0))
	if err := os.Mkdir(racine, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(racine, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := SynchroniserRacine(dossier, racine); err == nil {
		t.Error("dossier racine 0777 accepté")
	}
	lien := filepath.Join(filepath.Dir(racine), "lien")
	if err := os.Symlink(dossier, lien); err != nil {
		t.Fatal(err)
	}
	if err := SynchroniserRacine(dossier, lien); err == nil {
		t.Error("lien à la place du dossier racine accepté")
	}
}
