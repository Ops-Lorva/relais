package agent

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/pin"
)

const (
	pinLea  = "583920"
	pinMarc = "481516"
)

// listeTest rend une liste avec Léa (lea) et Marc (marc), sel propre à chacun.
func listeTest(t *testing.T) agentproto.Techniciens {
	t.Helper()
	tech := func(id int64, identifiant, nom, p string) agentproto.Technicien {
		kdf, err := pin.Nouveaux()
		if err != nil {
			t.Fatal(err)
		}
		e, err := pin.Empreinte(p, kdf)
		if err != nil {
			t.Fatal(err)
		}
		return agentproto.Technicien{UtilisateurID: id, Identifiant: identifiant, Nom: nom, KDF: kdf, Empreinte: base64.StdEncoding.EncodeToString(e)}
	}
	return agentproto.Techniciens{Version: 2, Liste: []agentproto.Technicien{
		tech(7, "lea", "Léa", pinLea), tech(9, "marc", "Marc", pinMarc),
	}}
}

func dossierTechniciens(t *testing.T) string {
	t.Helper()
	dossier := t.TempDir()
	tt, err := ChargerTechniciens(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.Stocker(listeTest(t)); err != nil {
		t.Fatal(err)
	}
	return dossier
}

// fileDe rend les messages technicien en attente dans la file.
func fileDe(t *testing.T, dossier string) []agentproto.ModeTechnicien {
	t.Helper()
	s, err := OuvrirSpool(dossier)
	if err != nil {
		t.Fatal(err)
	}
	var mts []agentproto.ModeTechnicien
	s.Vider(func(m agentproto.Message) error {
		var mt agentproto.ModeTechnicien
		if err := m.Lire(&mt); err != nil {
			t.Fatal(err)
		}
		mts = append(mts, mt)
		return nil
	})
	return mts
}

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func TestStockerTechniciens(t *testing.T) {
	dossier := dossierTechniciens(t)
	st, err := os.Stat(filepath.Join(dossier, "techniciens.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("techniciens.json : %v %v", st, err)
	}
	tt, err := ChargerTechniciens(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if l := tt.Liste(); len(l) != 2 || l[0].Identifiant != "lea" || tt.Version() != 2 {
		t.Fatalf("relue : %+v", l)
	}
	var envoye agentproto.Message
	err = tt.Gerer(mustMessage(t, agentproto.TTechniciens, agentproto.Techniciens{Version: 3}), func(m agentproto.Message) error {
		envoye = m
		return nil
	})
	var ok agentproto.TechniciensOK
	if err != nil || envoye.Type != agentproto.TTechniciensOK || envoye.Lire(&ok) != nil || ok.Version != 3 {
		t.Fatalf("acquittement : %+v %v", envoye, err)
	}
	if relue, _ := ChargerTechniciens(dossier); len(relue.Liste()) != 0 {
		t.Fatal("liste vide non enregistrée")
	}
}

func mustMessage(t *testing.T, typ string, v any) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEntrerTechnicien(t *testing.T) {
	dossier := dossierTechniciens(t)
	mt, err := EntrerTechnicien(dossier, "Lea", pinLea, "ssh", "127.0.0.1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if mt.Action != "entree" || mt.UtilisateurID != 7 || mt.Nom != "Léa" || mt.Origine != "ssh" || mt.Quand != t0.Unix() {
		t.Fatalf("entrée : %+v", mt)
	}
	mt, err = EntrerTechnicien(dossier, "lea", pinMarc, "local", "local", t0.Add(time.Second))
	if err != nil || mt.Action != "refus" || mt.UtilisateurID != 0 || mt.Nom != "" {
		t.Fatalf("PIN d'un autre : %+v %v", mt, err)
	}
	file := fileDe(t, dossier)
	if len(file) != 2 || file[0].Action != "entree" || file[1].Action != "refus" || file[1].Identifiant != "lea" {
		t.Fatalf("file : %+v", file)
	}
	if mt, err := EntrerTechnicien(dossier, "marc", "12a", "ssh", "127.0.0.1", t0.Add(2*time.Second)); err != nil || mt.Action != "refus" {
		t.Fatalf("PIN mal formé : %+v %v", mt, err)
	}
}

func TestIdentifiantInconnuIndiscernable(t *testing.T) {
	dossier := dossierTechniciens(t)
	// Chaque essai doit coûter exactement un calcul d'empreinte, aux mêmes
	// paramètres de coût, que l'identifiant soit connu ou non : on compte
	// les calculs plutôt que de mesurer des durées, instables sous charge.
	type cout struct {
		algo                string
		memoire, temps, sel uint32
		parallele           uint8
	}
	var calculs []cout
	avant := empreintePIN
	empreintePIN = func(p string, kdf pin.Parametres) ([]byte, error) {
		calculs = append(calculs, cout{kdf.Algo, kdf.Memoire, kdf.Temps, uint32(len(kdf.Sel)), kdf.Parallele})
		return avant(p, kdf)
	}
	t.Cleanup(func() { empreintePIN = avant })
	// Une adresse par tour : les limites d'essais n'entrent pas en jeu.
	source := ""
	essai := func(identifiant, p string, quand time.Time) (agentproto.ModeTechnicien, cout) {
		t.Helper()
		calculs = nil
		mt, err := EntrerTechnicien(dossier, identifiant, p, "web", source, quand)
		if err != nil {
			t.Fatal(err)
		}
		if len(calculs) != 1 {
			t.Fatalf("%s : %d calculs d'empreinte, 1 attendu", identifiant, len(calculs))
		}
		return mt, calculs[0]
	}

	quand := t0
	for i := range 4 {
		quand = quand.Add(time.Minute)
		source = fmt.Sprintf("192.168.1.%d", i+1)
		a, ca := essai("lea", "000111", quand)
		b, cb := essai(fmt.Sprintf("zoe%d", i), "000111", quand)
		_, cc := essai(fmt.Sprintf("zoe%d", i), "12", quand)
		b.Identifiant = a.Identifiant
		if a != b {
			t.Fatalf("réponses différentes : %+v / %+v", a, b)
		}
		if ca != cb || ca != cc {
			t.Fatalf("coûts différents : connu %+v, inconnu %+v, PIN mal formé %+v", ca, cb, cc)
		}
	}
}

// TestLimiteParIdentifiantEtSource : cinq échecs pour un identifiant
// depuis une adresse le bloquent depuis cette adresse seulement, avec un
// délai doublé à chaque nouvel échec ; le même technicien depuis une
// autre adresse, ou un autre technicien, n'est pas bloqué (F5, audit v1).
func TestLimiteParIdentifiantEtSource(t *testing.T) {
	dossier := dossierTechniciens(t)
	const a, b = "192.168.1.50", "192.168.1.60"
	quand := t0
	for range 5 {
		quand = quand.Add(time.Second)
		if mt, err := EntrerTechnicien(dossier, "lea", "000111", "web", a, quand); err != nil || mt.Action != "refus" {
			t.Fatalf("%+v %v", mt, err)
		}
	}
	// Léa est bloquée depuis a, même avec son PIN ; pas depuis b.
	if _, err := EntrerTechnicien(dossier, "lea", pinLea, "web", a, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("Léa non bloquée depuis a : %v", err)
	}
	if mt, err := EntrerTechnicien(dossier, "lea", pinLea, "web", b, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("Léa depuis b : %+v %v", mt, err)
	}
	if mt, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", a, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("Marc depuis a : %+v %v", mt, err)
	}
	// 30 s de blocage, puis doublé à chaque nouvel échec.
	quand = quand.Add(31 * time.Second)
	if mt, err := EntrerTechnicien(dossier, "lea", "000111", "web", a, quand); err != nil || mt.Action != "refus" {
		t.Fatalf("après 30 s : %+v %v", mt, err)
	}
	if _, err := EntrerTechnicien(dossier, "lea", pinLea, "web", a, quand.Add(45*time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("blocage non doublé : %v", err)
	}
	quand = quand.Add(61 * time.Second)
	if mt, err := EntrerTechnicien(dossier, "lea", pinLea, "web", a, quand); err != nil || mt.Action != "entree" {
		t.Fatalf("après 60 s : %+v %v", mt, err)
	}
	// Le succès a remis à zéro les comptes de la paire et de l'adresse.
	for range 4 {
		quand = quand.Add(time.Second)
		EntrerTechnicien(dossier, "lea", "000111", "web", a, quand)
	}
	if mt, err := EntrerTechnicien(dossier, "lea", pinLea, "web", a, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("compte non remis à zéro : %+v %v", mt, err)
	}
	// Le blocage d'un identifiant inconnu est le même : pas d'oracle.
	for range 5 {
		EntrerTechnicien(dossier, "zoe", "000111", "web", b, quand)
	}
	if _, err := EntrerTechnicien(dossier, "zoe", "000111", "web", b, quand); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("identifiant inconnu non bloqué : %v", err)
	}
}

// TestLimiteParSource : une adresse qui essaie de nombreux identifiants
// est bloquée, délai croissant, sans gêner une autre adresse.
func TestLimiteParSource(t *testing.T) {
	dossier := dossierTechniciens(t)
	const a, b = "192.168.1.50", "192.168.1.60"
	quand := t0
	for i := range echecsSource {
		quand = quand.Add(time.Second)
		if _, err := EntrerTechnicien(dossier, fmt.Sprintf("x%d", i), "000111", "web", a, quand); err != nil {
			t.Fatalf("essai %d : %v", i, err)
		}
	}
	if _, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", a, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("source non bloquée : %v", err)
	}
	if mt, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", b, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("autre source : %+v %v", mt, err)
	}
	quand = quand.Add(blocageInitial + time.Second)
	if mt, err := EntrerTechnicien(dossier, "y", "000111", "web", a, quand); err != nil || mt.Action != "refus" {
		t.Fatalf("après le premier blocage : %+v %v", mt, err)
	}
	if _, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", a, quand.Add(blocageInitial+time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("blocage de la source non doublé : %v", err)
	}
	// Une adresse IPv6 compte par /64.
	for i := range echecsSource {
		EntrerTechnicien(dossier, fmt.Sprintf("v%d", i), "000111", "web", fmt.Sprintf("fd00::%x", i+1), quand)
	}
	if _, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", "fd00::ffff", quand); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("/64 non bloqué : %v", err)
	}
}

// TestPlafondGlobal : beaucoup d'échecs, de toutes adresses, ralentissent
// les adresses qui ont échoué, sans jamais verrouiller le boîtier : un
// technicien venu d'une adresse sans échec entre aussitôt. Un autre
// processus voit le même état.
func TestPlafondGlobal(t *testing.T) {
	dossier := dossierTechniciens(t)
	quand := t0
	for i := range echecsGlobal {
		quand = quand.Add(time.Second)
		if _, err := EntrerTechnicien(dossier, "lea", "000111", "web", fmt.Sprintf("10.0.0.%d", i+1), quand); err != nil {
			t.Fatalf("essai %d : %v", i, err)
		}
	}
	// 10.0.0.1 n'a qu'un échec, mais le plafond est atteint : ralentie.
	if sortie := entrerDansUnAutreProcessus(t, dossier, "lea", pinLea, "10.0.0.1", quand.Add(time.Second)); !strings.Contains(sortie, ErrTropDEssais.Error()) {
		t.Fatalf("autre processus : %q", sortie)
	}
	if mt, err := EntrerTechnicien(dossier, "lea", pinLea, "web", "10.0.0.1", quand.Add(ralentissement+time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("après le ralentissement : %+v %v", mt, err)
	}
	// Une adresse sans échec n'est jamais retenue.
	if mt, err := EntrerTechnicien(dossier, "marc", pinMarc, "web", "10.0.1.1", quand.Add(2*time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("technicien d'une autre adresse : %+v %v", mt, err)
	}
	if mt, err := EntrerTechnicien(dossier, "lea", pinLea, "local", "local", quand.Add(2*time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("console locale : %+v %v", mt, err)
	}
}

// TestEssaisBornes : des milliers d'identifiants et d'adresses ne font
// pas grossir pin_essais.json sans fin.
func TestEssaisBornes(t *testing.T) {
	dossier := dossierTechniciens(t)
	remplacerEmpreinte(t)
	quand := t0
	for i := range 3000 {
		quand = quand.Add(time.Second)
		EntrerTechnicien(dossier, fmt.Sprintf("id%d", i), "000111", "web", fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255), quand)
	}
	e, err := lireEssais(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Paires) > maxEntrees || len(e.Sources) > maxEntrees || len(e.Global) > echecsGlobal*4 {
		t.Fatalf("%d paires, %d sources, %d échecs globaux", len(e.Paires), len(e.Sources), len(e.Global))
	}
}

// entrerDansUnAutreProcessus relance le binaire de test sur
// TestAideAutreProcessus et rend sa sortie.
func entrerDansUnAutreProcessus(t *testing.T, dossier, identifiant, p, source string, quand time.Time) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAideAutreProcessus$")
	cmd.Env = append(os.Environ(), "RELAIS_AIDE_DOSSIER="+dossier, "RELAIS_AIDE_ID="+identifiant, "RELAIS_AIDE_SOURCE="+source,
		"RELAIS_AIDE_PIN="+p, "RELAIS_AIDE_QUAND="+strconv.FormatInt(quand.Unix(), 10))
	sortie, _ := cmd.CombinedOutput()
	return string(sortie)
}

func TestAideAutreProcessus(t *testing.T) {
	dossier := os.Getenv("RELAIS_AIDE_DOSSIER")
	if dossier == "" {
		t.Skip("lancé seulement par entrerDansUnAutreProcessus")
	}
	quand, _ := strconv.ParseInt(os.Getenv("RELAIS_AIDE_QUAND"), 10, 64)
	mt, err := EntrerTechnicien(dossier, os.Getenv("RELAIS_AIDE_ID"), os.Getenv("RELAIS_AIDE_PIN"), "web", os.Getenv("RELAIS_AIDE_SOURCE"), time.Unix(quand, 0))
	fmt.Printf("résultat : %+v %v\n", mt, err)
}

func BenchmarkVerification(b *testing.B) {
	dossier := b.TempDir()
	tt, _ := ChargerTechniciens(dossier)
	kdf, _ := pin.Nouveaux()
	e, _ := pin.Empreinte(pinLea, kdf)
	tt.Stocker(agentproto.Techniciens{Version: 1, Liste: []agentproto.Technicien{
		{UtilisateurID: 7, Identifiant: "lea", Nom: "Léa", KDF: kdf, Empreinte: base64.StdEncoding.EncodeToString(e)},
	}})
	quand := t0
	for b.Loop() {
		quand = quand.Add(time.Hour) // hors des limites d'essais
		if _, err := EntrerTechnicien(dossier, "lea", pinLea, "local", "local", quand); err != nil {
			b.Fatal(err)
		}
	}
}

// remplacerEmpreinte remplace le calcul argon2id par un calcul rapide.
func remplacerEmpreinte(t *testing.T) {
	t.Helper()
	avant := empreintePIN
	empreintePIN = func(p string, _ pin.Parametres) ([]byte, error) {
		return []byte(p), nil
	}
	t.Cleanup(func() { empreintePIN = avant })
}
