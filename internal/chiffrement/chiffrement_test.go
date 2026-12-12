package chiffrement

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Size of a full encrypted block: 64 KiB of plaintext + GCM tag.
const blocChiffre = TailleBloc + 16

func trousseau(t *testing.T) *Trousseau {
	t.Helper()
	cle := make([]byte, TailleCle)
	if _, err := rand.Read(cle); err != nil {
		t.Fatal(err)
	}
	tr, err := NouveauTrousseau(cle)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func aleatoire(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// chiffrerFlux passes clair through Ecrivain, in slices of 1000 bytes.
func chiffrerFlux(t *testing.T, tr *Trousseau, clair []byte) []byte {
	t.Helper()
	var sortie bytes.Buffer
	w, err := tr.Ecrivain(&sortie)
	if err != nil {
		t.Fatal(err)
	}
	for reste := clair; len(reste) > 0; {
		n := min(1000, len(reste))
		if _, err := w.Write(reste[:n]); err != nil {
			t.Fatal(err)
		}
		reste = reste[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return sortie.Bytes()
}

// dechiffrerFlux reads back a stream in slices of 1000 bytes.
func dechiffrerFlux(tr *Trousseau, chiffre []byte) ([]byte, error) {
	r, err := tr.Lecteur(bytes.NewReader(chiffre))
	if err != nil {
		return nil, err
	}
	var clair bytes.Buffer
	tranche := make([]byte, 1000)
	for {
		n, err := r.Read(tranche)
		clair.Write(tranche[:n])
		if err == io.EOF {
			return clair.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func TestScellerOuvrir(t *testing.T) {
	tr := trousseau(t)
	scelle, err := tr.Sceller([]byte("wifi-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(scelle, []byte("wifi-secret")) {
		t.Fatal("le clair apparaît dans le scellé")
	}
	clair, err := tr.Ouvrir(scelle)
	if err != nil {
		t.Fatal(err)
	}
	if string(clair) != "wifi-secret" {
		t.Fatalf("clair = %q", clair)
	}
}

func TestFormatEntete(t *testing.T) {
	tr := trousseau(t)
	scelle, err := tr.Sceller(nil)
	if err != nil {
		t.Fatal(err)
	}
	// "RLV1" 4 + id 8 + wrapped key 60 + prefix 7 + an empty block (tag 16).
	if len(scelle) != 4+8+60+7+16 {
		t.Fatalf("taille = %d", len(scelle))
	}
	if string(scelle[:4]) != "RLV1" {
		t.Fatalf("magique = %q", scelle[:4])
	}
}

func TestFluxGros(t *testing.T) {
	tr := trousseau(t)
	clair := aleatoire(t, 5<<20+17)
	chiffre := chiffrerFlux(t, tr, clair)
	relu, err := dechiffrerFlux(tr, chiffre)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(relu, clair) {
		t.Fatal("aller-retour différent")
	}
}

func TestFluxVide(t *testing.T) {
	tr := trousseau(t)
	chiffre := chiffrerFlux(t, tr, nil)
	if len(chiffre) != tailleEntete+16 {
		t.Fatalf("flux vide de %d octets, un seul bloc vide attendu", len(chiffre))
	}
	relu, err := dechiffrerFlux(tr, chiffre)
	if err != nil {
		t.Fatal(err)
	}
	if len(relu) != 0 {
		t.Fatalf("relu %d octets", len(relu))
	}
}

func TestFluxMultipleDeBloc(t *testing.T) {
	tr := trousseau(t)
	clair := aleatoire(t, 2*TailleBloc)
	chiffre := chiffrerFlux(t, tr, clair)
	// Two full blocks, the second marked last: no extra empty block.
	if len(chiffre) != tailleEntete+2*blocChiffre {
		t.Fatalf("taille = %d", len(chiffre))
	}
	relu, err := dechiffrerFlux(tr, chiffre)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(relu, clair) {
		t.Fatal("aller-retour différent")
	}
}

func TestFluxTronque(t *testing.T) {
	tr := trousseau(t)
	clair := aleatoire(t, 2*TailleBloc+100)
	chiffre := chiffrerFlux(t, tr, clair)
	cas := map[string][]byte{
		"dernier bloc retiré":    chiffre[:tailleEntete+2*blocChiffre],
		"dernier bloc raccourci": chiffre[:len(chiffre)-1],
		"bloc plein raccourci":   chiffre[:tailleEntete+blocChiffre-5],
		"aucun bloc":             chiffre[:tailleEntete],
		"entête raccourcie":      chiffre[:tailleEntete-1],
	}
	for nom, flux := range cas {
		if _, err := dechiffrerFlux(tr, flux); err == nil {
			t.Errorf("%s : lecture sans erreur", nom)
		}
	}
}

func TestFluxMultipleDeBlocTronque(t *testing.T) {
	tr := trousseau(t)
	chiffre := chiffrerFlux(t, tr, aleatoire(t, 2*TailleBloc))
	if _, err := dechiffrerFlux(tr, chiffre[:tailleEntete+blocChiffre]); err == nil {
		t.Fatal("dernier bloc plein retiré : lecture sans erreur")
	}
}

func TestFluxAltere(t *testing.T) {
	tr := trousseau(t)
	chiffre := chiffrerFlux(t, tr, aleatoire(t, 3*TailleBloc+10))
	for _, pos := range []int{5, 20, tailleEntete - 1, tailleEntete + blocChiffre + 7, len(chiffre) / 2, len(chiffre) - 1} {
		altere := bytes.Clone(chiffre)
		altere[pos] ^= 0x01
		if _, err := dechiffrerFlux(tr, altere); err == nil {
			t.Errorf("octet %d modifié : lecture sans erreur", pos)
		}
	}
}

func TestFluxBlocsReordonnes(t *testing.T) {
	tr := trousseau(t)
	chiffre := chiffrerFlux(t, tr, aleatoire(t, 3*TailleBloc+10))
	b0 := chiffre[tailleEntete : tailleEntete+blocChiffre]
	b1 := chiffre[tailleEntete+blocChiffre : tailleEntete+2*blocChiffre]
	var reordonne []byte
	reordonne = append(reordonne, chiffre[:tailleEntete]...)
	reordonne = append(reordonne, b1...)
	reordonne = append(reordonne, b0...)
	reordonne = append(reordonne, chiffre[tailleEntete+2*blocChiffre:]...)
	if _, err := dechiffrerFlux(tr, reordonne); err == nil {
		t.Fatal("blocs permutés : lecture sans erreur")
	}
}

func TestFluxBlocAjoute(t *testing.T) {
	tr := trousseau(t)
	chiffre := chiffrerFlux(t, tr, aleatoire(t, TailleBloc+10))
	allonge := append(bytes.Clone(chiffre), chiffre[tailleEntete:tailleEntete+blocChiffre]...)
	if _, err := dechiffrerFlux(tr, allonge); err == nil {
		t.Fatal("données après le dernier bloc : lecture sans erreur")
	}
}

func TestMauvaiseCle(t *testing.T) {
	a, b := trousseau(t), trousseau(t)
	scelle, err := a.Sceller([]byte("wifi-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ouvrir(scelle); !errors.Is(err, ErrMauvaiseCle) {
		t.Fatalf("Ouvrir : err = %v", err)
	}
	chiffre := chiffrerFlux(t, a, []byte("console"))
	if _, err := b.Lecteur(bytes.NewReader(chiffre)); !errors.Is(err, ErrMauvaiseCle) {
		t.Fatalf("Lecteur : err = %v", err)
	}
}

func TestTemoin(t *testing.T) {
	a, b := trousseau(t), trousseau(t)
	temoin, err := a.Temoin()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.VerifierTemoin(temoin); err != nil {
		t.Fatalf("bonne clé : %v", err)
	}
	if err := b.VerifierTemoin(temoin); !errors.Is(err, ErrMauvaiseCle) {
		t.Fatalf("autre clé : err = %v", err)
	}
	// A valid check value that does not contain the expected text is
	// refused.
	autre, err := a.Sceller([]byte("autre chose"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.VerifierTemoin(autre); err == nil {
		t.Fatal("témoin au mauvais contenu accepté")
	}
}

func TestChargerCle(t *testing.T) {
	cle := aleatoire(t, TailleCle)
	b64 := base64.StdEncoding.EncodeToString(cle)

	got, source, err := ChargerCle("  "+b64+"\n", "")
	if err != nil || source != "env" || !bytes.Equal(got, cle) {
		t.Fatalf("env : %v %q %v", got, source, err)
	}

	chemin := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(chemin, []byte(b64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, source, err = ChargerCle("", chemin)
	if err != nil || source != "fichier" || !bytes.Equal(got, cle) {
		t.Fatalf("fichier : %v %q %v", got, source, err)
	}

	courte := base64.StdEncoding.EncodeToString(aleatoire(t, 31))
	cas := map[string][2]string{
		"31 octets":          {courte, ""},
		"pas du base64":      {"pas-du-base64!", ""},
		"aucune des deux":    {"", ""},
		"les deux":           {b64, chemin},
		"fichier absent":     {"", filepath.Join(t.TempDir(), "absent")},
		"valeur que espaces": {"  \n", ""},
	}
	for nom, c := range cas {
		if _, _, err := ChargerCle(c[0], c[1]); err == nil {
			t.Errorf("%s : aucune erreur", nom)
		}
	}
}

func TestDeuxChiffrementsDifferents(t *testing.T) {
	tr := trousseau(t)
	a, err := tr.Sceller([]byte("wifi-secret"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := tr.Sceller([]byte("wifi-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("deux scellés identiques")
	}
}

type ecritureEnPanne struct{}

func (ecritureEnPanne) Write([]byte) (int, error) { return 0, errors.New("disque plein") }

func TestErreurSansObjet(t *testing.T) {
	tr := trousseau(t)
	if w, err := tr.Ecrivain(ecritureEnPanne{}); err == nil || w != nil {
		t.Fatalf("Ecrivain : w = %v, err = %v", w, err)
	}
	if r, err := tr.Lecteur(bytes.NewReader(nil)); err == nil || r != nil {
		t.Fatalf("Lecteur : r = %v, err = %v", r, err)
	}
}

// TestFluxMemoireBornee checks that the allocated memory does not follow
// the stream's size: 32 MiB encrypted then read back staying under 1 MiB
// of allocations.
func TestFluxMemoireBornee(t *testing.T) {
	tr := trousseau(t)
	const taille = 32 << 20
	tranche := make([]byte, 32<<10)

	var chiffre bytes.Buffer
	chiffre.Grow(taille + taille/TailleBloc*tailleTag + 1024)
	var avant, apres runtime.MemStats
	runtime.ReadMemStats(&avant)
	w, err := tr.Ecrivain(&chiffre)
	if err != nil {
		t.Fatal(err)
	}
	for ecrit := 0; ecrit < taille; ecrit += len(tranche) {
		if _, err := w.Write(tranche); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&apres)
	if alloue := apres.TotalAlloc - avant.TotalAlloc; alloue > 1<<20 {
		t.Errorf("Ecrivain : %d octets alloués", alloue)
	}

	runtime.ReadMemStats(&avant)
	r, err := tr.Lecteur(bytes.NewReader(chiffre.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.CopyBuffer(io.Discard, struct{ io.Reader }{r}, tranche)
	if err != nil || n != taille {
		t.Fatalf("relu %d, err = %v", n, err)
	}
	runtime.ReadMemStats(&apres)
	if alloue := apres.TotalAlloc - avant.TotalAlloc; alloue > 1<<20 {
		t.Errorf("Lecteur : %d octets alloués", alloue)
	}
}

func TestDeriver(t *testing.T) {
	tr := trousseau(t)
	a, b := tr.Deriver("wireguard"), tr.Deriver("wireguard")
	if len(a) != 32 || !bytes.Equal(a, b) {
		t.Fatalf("dérivation instable : %x / %x", a, b)
	}
	if c := tr.Deriver("webhook"); bytes.Equal(a, c) {
		t.Fatal("même clé pour deux usages")
	}
	autre, err := NouveauTrousseau(bytes.Repeat([]byte{7}, TailleCle))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, autre.Deriver("wireguard")) || bytes.Equal(a, tr.cle) {
		t.Fatal("dérivation indépendante de la clé maîtresse")
	}
}

// TestReemballer: rewrapping the header under another key leaves the
// blocks as they are and the object readable by that key only.
func TestReemballer(t *testing.T) {
	a, b := trousseau(t), trousseau(t)
	for _, clair := range [][]byte{nil, []byte("wifi-secret"), aleatoire(t, 3*TailleBloc+17)} {
		scelle := chiffrerFlux(t, a, clair)
		if !EstScelle(scelle) || !a.Possede(scelle) || b.Possede(scelle) {
			t.Fatal("en-tête non reconnu")
		}
		entete, err := a.Reemballer(scelle[:TailleEntete], b)
		if err != nil {
			t.Fatal(err)
		}
		if len(entete) != TailleEntete || !b.Possede(entete) {
			t.Fatalf("nouvel en-tête de %d octets", len(entete))
		}
		nouveau := append(entete, scelle[TailleEntete:]...)
		relu, err := dechiffrerFlux(b, nouveau)
		if err != nil || !bytes.Equal(relu, clair) {
			t.Fatalf("relecture : %v", err)
		}
		if _, err := a.Ouvrir(nouveau); !errors.Is(err, ErrMauvaiseCle) {
			t.Fatalf("ancienne clé : err = %v", err)
		}
		// The header of another key, or an altered one, is refused.
		if _, err := b.Reemballer(scelle[:TailleEntete], a); !errors.Is(err, ErrMauvaiseCle) {
			t.Fatalf("autre clé : err = %v", err)
		}
		altere := bytes.Clone(scelle[:TailleEntete])
		altere[30] ^= 1
		if _, err := a.Reemballer(altere, b); err == nil {
			t.Fatal("en-tête altéré réemballé")
		}
	}
	if EstScelle([]byte("RLV")) || EstScelle([]byte("#!/bin/sh\necho")) {
		t.Fatal("faux en-tête reconnu")
	}
}
