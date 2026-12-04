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

// racineTest : état de l'agent (confiance.json, compte relais) et copie
// root des clés, dans deux dossiers de test.
func racineTest(t *testing.T) (dossier, racine string) {
	t.Helper()
	r := t.TempDir()
	dossier, racine = filepath.Join(r, "etat"), filepath.Join(r, "racine")
	if err := os.Mkdir(dossier, 0o700); err != nil {
		t.Fatal(err)
	}
	return dossier, racine
}

// signeePar dit si la copie root vérifie une charge signée par k.
func signeePar(racine string, k cleTest) bool {
	charge := []byte("relais-agent-v1\n0.5.1\narm64\n00\n")
	return VerifierSignature(racine, k.id, charge, signature.Signer(k.priv, charge)) == nil
}

// ecrireConfianceBrute réécrit confiance.json comme le ferait un compte
// relais compromis.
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

// TestRacinePremierPassage : copie root vide, les clés de confiance.json
// sont prises (confiance au premier passage), dans un dossier et un
// fichier lisibles de tous, écrits par le seul propriétaire.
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

// TestRacineIgnoreUneCleReecrite : la copie root tient la clé du hub ; un
// compte relais qui réécrit confiance.json avec sa clé (« premiere », ou
// rotation sans signature valide, ou acceptée par un « technicien ») n'y
// entre pas.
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

// TestRacineRotation : une clé reçue avec une rotation signée par une clé
// déjà dans la copie root y entre (charge relais-cle-v1), et ainsi de
// suite le long d'une chaîne.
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

// TestRacineAccepterParRoot : une clé acceptée par un technicien côté
// agent n'entre dans la copie root que par « sudo relais-agent maj
// accepter <empreinte> », empreinte SHA256 complète.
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

// TestRacineDossierOuvert : un dossier racine inscriptible par d'autres,
// ou un lien, est refusé.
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
