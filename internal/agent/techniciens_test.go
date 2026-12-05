package agent

import (
	"bytes"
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

	// Essais espacés de plus que le ralentissement par identifiant.
	quand := t0
	for i := range 4 {
		source = fmt.Sprintf("192.168.1.%d", i+1)
		a, ca := essai("lea", "000111", quand.Add(time.Minute))
		b, cb := essai(fmt.Sprintf("zoe%d", i), "000111", quand.Add(2*time.Minute))
		_, cc := essai(fmt.Sprintf("zoe%d", i), "12", quand.Add(3*time.Minute))
		quand = quand.Add(3 * time.Minute)
		b.Identifiant = a.Identifiant
		b.Quand = a.Quand
		if a != b {
			t.Fatalf("réponses différentes : %+v / %+v", a, b)
		}
		if ca != cb || ca != cc {
			t.Fatalf("coûts différents : connu %+v, inconnu %+v, PIN mal formé %+v", ca, cb, cc)
		}
	}
}

// essayer rend nil si l'essai a été mené (entrée ou refus), l'erreur
// sinon.
func essayer(dossier, identifiant, p, source string, quand time.Time) (agentproto.ModeTechnicien, error) {
	return EntrerTechnicien(dossier, identifiant, p, "web", source, quand)
}

// TestLimiteParIdentifiantEtSource : cinq échecs pour un identifiant
// depuis une adresse bloquent ce couple, délai doublé à chaque nouvel
// échec ; le même technicien depuis une autre adresse n'est que ralenti
// (ralentiIdentifiant au plus), jamais bloqué ; un autre technicien n'est
// pas gêné (F5, audit v1).
func TestLimiteParIdentifiantEtSource(t *testing.T) {
	dossier := dossierTechniciens(t)
	const a, b = "192.168.1.50", "192.168.1.60"
	quand := t0
	for range echecsAvantBlocage {
		quand = quand.Add(time.Second)
		if mt, err := essayer(dossier, "lea", "000111", a, quand); err != nil || mt.Action != "refus" {
			t.Fatalf("%+v %v", mt, err)
		}
	}
	if _, err := essayer(dossier, "lea", pinLea, a, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("couple non bloqué : %v", err)
	}
	// Depuis b : ralentie, jamais plus de ralentiIdentifiant.
	if _, err := essayer(dossier, "lea", pinLea, b, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("identifiant non ralenti : %v", err)
	}
	if mt, err := essayer(dossier, "lea", pinLea, b, quand.Add(ralentiIdentifiant)); err != nil || mt.Action != "entree" {
		t.Fatalf("Léa depuis b après %v : %+v %v", ralentiIdentifiant, mt, err)
	}
	if mt, err := essayer(dossier, "marc", pinMarc, a, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("Marc depuis a : %+v %v", mt, err)
	}
	// Couple (lea, a) : 30 s, puis doublé à chaque nouvel échec.
	quand = quand.Add(ralentiIdentifiant + time.Second)
	if mt, err := essayer(dossier, "lea", "000111", a, quand); err != nil || mt.Action != "refus" {
		t.Fatalf("après 30 s : %+v %v", mt, err)
	}
	if _, err := essayer(dossier, "lea", pinLea, a, quand.Add(45*time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("blocage non doublé : %v", err)
	}
	quand = quand.Add(61 * time.Second)
	if mt, err := essayer(dossier, "lea", pinLea, a, quand); err != nil || mt.Action != "entree" {
		t.Fatalf("après 60 s : %+v %v", mt, err)
	}
	// Le blocage d'un identifiant inconnu est le même : pas d'oracle.
	for i := range echecsAvantBlocage {
		essayer(dossier, "zoe", "000111", b, quand.Add(time.Duration(i+1)*time.Second))
	}
	if _, err := essayer(dossier, "zoe", "000111", b, quand.Add((echecsAvantBlocage+1)*time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("identifiant inconnu non bloqué : %v", err)
	}
}

// TestReussiteNeRemetQueLeCouple : une entrée réussie n'efface que le
// compteur de son couple, ni celui de l'adresse, ni celui de
// l'identifiant : un compte connu ne rend pas d'essais contre les autres.
func TestReussiteNeRemetQueLeCouple(t *testing.T) {
	dossier := dossierTechniciens(t)
	const a = "192.168.1.50"
	quand := t0
	for i := range echecsSource - 1 {
		quand = quand.Add(time.Second)
		if _, err := essayer(dossier, fmt.Sprintf("x%d", i), "000111", a, quand); err != nil {
			t.Fatalf("essai %d : %v", i, err)
		}
	}
	if mt, err := essayer(dossier, "marc", pinMarc, a, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("Marc : %+v %v", mt, err)
	}
	essayer(dossier, "y", "000111", a, quand.Add(2*time.Second))
	if _, err := essayer(dossier, "marc", pinMarc, a, quand.Add(3*time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("adresse remise à zéro par une réussite : %v", err)
	}
	// Identifiant : quatre échecs, une réussite, un échec : ralenti.
	dossier = dossierTechniciens(t)
	for i := range echecsAvantBlocage - 1 {
		essayer(dossier, "lea", "000111", fmt.Sprintf("10.1.0.%d", i+1), t0.Add(time.Duration(i)*time.Second))
	}
	if mt, err := essayer(dossier, "lea", pinLea, "10.1.1.1", t0.Add(10*time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("Léa : %+v %v", mt, err)
	}
	essayer(dossier, "lea", "000111", "10.1.0.9", t0.Add(11*time.Second))
	if _, err := essayer(dossier, "lea", pinLea, "10.1.1.2", t0.Add(12*time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("identifiant remis à zéro par une réussite : %v", err)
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
		if _, err := essayer(dossier, fmt.Sprintf("x%d", i), "000111", a, quand); err != nil {
			t.Fatalf("essai %d : %v", i, err)
		}
	}
	if _, err := essayer(dossier, "marc", pinMarc, a, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("source non bloquée : %v", err)
	}
	if mt, err := essayer(dossier, "marc", pinMarc, b, quand.Add(time.Second)); err != nil || mt.Action != "entree" {
		t.Fatalf("autre source : %+v %v", mt, err)
	}
	quand = quand.Add(blocageInitial + time.Minute)
	if mt, err := essayer(dossier, "y", "000111", a, quand); err != nil || mt.Action != "refus" {
		t.Fatalf("après le premier blocage : %+v %v", mt, err)
	}
	if _, err := essayer(dossier, "marc", pinMarc, a, quand.Add(blocageInitial+time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("blocage de la source non doublé : %v", err)
	}
	// Une adresse IPv6 compte par /64.
	dossier = dossierTechniciens(t)
	for i := range echecsSource {
		essayer(dossier, fmt.Sprintf("v%d", i), "000111", fmt.Sprintf("fd00::%x", i+1), t0.Add(time.Duration(i)*ralentiGlobal))
	}
	if _, err := essayer(dossier, "marc", pinMarc, "fd00::ffff", t0.Add((echecsSource-1)*ralentiGlobal+time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("/64 non bloqué : %v", err)
	}
}

// TestPlafondGlobal : au-delà de echecsGlobal échecs dans la fenêtre,
// toutes adresses, chaque essai attend ralentiGlobal après le dernier
// échec, même d'une adresse jamais vue : le boîtier ralentit, il ne se
// verrouille jamais. Un autre processus voit le même état.
func TestPlafondGlobal(t *testing.T) {
	dossier := dossierTechniciens(t)
	remplacerEmpreinte(t)
	quand := t0
	for i := range echecsGlobal {
		quand = quand.Add(time.Second)
		if _, err := essayer(dossier, fmt.Sprintf("x%d", i), "000111", fmt.Sprintf("10.0.0.%d", i+1), quand); err != nil {
			t.Fatalf("essai %d : %v", i, err)
		}
	}
	if sortie := entrerDansUnAutreProcessus(t, dossier, "marc", pinMarc, "10.0.1.1", quand.Add(time.Second)); !strings.Contains(sortie, ErrTropDEssais.Error()) {
		t.Fatalf("adresse jamais vue, autre processus : %q", sortie)
	}
	if mt, err := essayer(dossier, "marc", pinMarc, "10.0.1.1", quand.Add(ralentiGlobal)); err != nil || mt.Action != "entree" {
		t.Fatalf("après %v : %+v %v", ralentiGlobal, mt, err)
	}
}

// TestPlafondParIdentifiant : un attaquant qui change d'adresse à chaque
// essai, une heure durant, ne mène pas plus de echecsAvantBlocage +
// 1 h / ralentiIdentifiant essais contre un identifiant : 5 + 60 = 65 par
// heure, soit plus de 7 000 h (environ 10 mois) pour couvrir la moitié
// des 10⁶ PIN à 6 chiffres. Le technicien légitime, d'une autre adresse,
// n'attend jamais plus de ralentiIdentifiant.
func TestPlafondParIdentifiant(t *testing.T) {
	dossier := dossierTechniciens(t)
	remplacerEmpreinte(t)
	maxParHeure := echecsAvantBlocage + int(time.Hour/ralentiIdentifiant)
	if maxParHeure != 65 {
		t.Fatalf("plafond par heure : %d", maxParHeure)
	}
	menes := 0
	for s := range 3600 {
		quand := t0.Add(time.Duration(s) * time.Second)
		source := fmt.Sprintf("10.%d.%d.%d", 1+s>>16, s>>8&255, s&255)
		if _, err := essayer(dossier, "lea", "000111", source, quand); err == nil {
			menes++
		} else if !errors.Is(err, ErrTropDEssais) {
			t.Fatal(err)
		}
	}
	if menes > maxParHeure {
		t.Fatalf("%d essais menés en une heure, %d au plus", menes, maxParHeure)
	}
	// Sous attaque : Léa entre en attendant au plus ralentiIdentifiant.
	fin := t0.Add(time.Hour)
	ok := false
	for d := time.Duration(0); d <= ralentiIdentifiant; d += time.Second {
		if mt, err := essayer(dossier, "lea", pinLea, "192.168.9.9", fin.Add(d)); err == nil && mt.Action == "entree" {
			ok = true
			break
		}
	}
	if !ok {
		t.Fatalf("Léa n'entre pas en %v", ralentiIdentifiant)
	}
}

// TestEvictionNeRendPasDEssais : une table pleine (adresses, couples)
// n'oublie aucun compteur : une adresse bloquée le reste, et une adresse
// nouvelle est ralentie comme au plafond global.
func TestEvictionNeRendPasDEssais(t *testing.T) {
	dossier := dossierTechniciens(t)
	remplacerEmpreinte(t)
	const a = "192.168.1.50"
	quand := t0
	for i := range echecsSource {
		quand = quand.Add(time.Second)
		essayer(dossier, fmt.Sprintf("a%d", i), "000111", a, quand)
	}
	// L'attaquant remplit les tables depuis d'autres adresses, chacune
	// au-delà de ralentiGlobal de la précédente.
	for i := range 3 * maxEntrees {
		quand = quand.Add(ralentiGlobal)
		essayer(dossier, fmt.Sprintf("r%d", i), "000111", fmt.Sprintf("10.2.%d.%d", i>>8, i&255), quand)
	}
	e, err := lireEssais(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Paires) > maxEntrees || len(e.Sources) > maxEntrees || e.Sources[a] == nil {
		t.Fatalf("%d couples, %d adresses, %s oubliée : %v", len(e.Paires), len(e.Sources), a, e.Sources[a] == nil)
	}
	if _, err := essayer(dossier, "marc", pinMarc, "10.3.0.1", quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("adresse nouvelle, table pleine : %v", err)
	}
	if mt, err := essayer(dossier, "marc", pinMarc, "10.3.0.1", quand.Add(ralentiGlobal)); err != nil || mt.Action != "entree" {
		t.Fatalf("adresse nouvelle après %v : %+v %v", ralentiGlobal, mt, err)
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
		essayer(dossier, fmt.Sprintf("id%d", i), "000111", fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255), quand)
	}
	e, err := lireEssais(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Paires) > maxEntrees || len(e.Sources) > maxEntrees || len(e.Global) > 2*echecsGlobal ||
		len(e.ParIdentifiant) > 2+seauxInconnus {
		t.Fatalf("%d couples, %d adresses, %d échecs globaux, %d identifiants", len(e.Paires), len(e.Sources), len(e.Global), len(e.ParIdentifiant))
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
	vrais := map[string][]byte{} // PIN des techniciens et sel → empreinte
	empreintePIN = func(p string, kdf pin.Parametres) ([]byte, error) {
		if p != pinLea && p != pinMarc {
			return []byte(p), nil
		}
		cle := p + string(kdf.Sel)
		if vrais[cle] == nil {
			e, err := avant(p, kdf)
			if err != nil {
				return nil, err
			}
			vrais[cle] = e
		}
		return vrais[cle], nil
	}
	t.Cleanup(func() { empreintePIN = avant })
}

// listeEnveloppee rend listeTest enveloppée par cle, comme l'envoie un hub
// qui donne à chaque boîtier sa propre empreinte (E1 de l'audit v1).
func listeEnveloppee(t *testing.T, cle []byte) agentproto.Techniciens {
	t.Helper()
	l := listeTest(t)
	for i := range l.Liste {
		e, _ := base64.StdEncoding.DecodeString(l.Liste[i].Empreinte)
		l.Liste[i].Empreinte = base64.StdEncoding.EncodeToString(pin.Envelopper(cle, e))
	}
	l.Cle = base64.StdEncoding.EncodeToString(cle)
	return l
}

// TestPINEnveloppe : la clé du boîtier est gardée à part (pin_cle.bin,
// 0600), jamais dans techniciens.json ; le bon PIN entre. Copié sur un
// autre boîtier (autre clé) ou sans sa clé, techniciens.json ne fait
// entrer personne.
func TestPINEnveloppe(t *testing.T) {
	remplacerEmpreinte(t)
	cleA, cleB := bytes.Repeat([]byte{1}, pin.TailleCleBoitier), bytes.Repeat([]byte{2}, pin.TailleCleBoitier)
	stocker := func(l agentproto.Techniciens) string {
		dossier := t.TempDir()
		tt, err := ChargerTechniciens(dossier)
		if err != nil {
			t.Fatal(err)
		}
		if err := tt.Stocker(l); err != nil {
			t.Fatal(err)
		}
		return dossier
	}
	a := stocker(listeEnveloppee(t, cleA))
	st, err := os.Stat(filepath.Join(a, "pin_cle.bin"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("pin_cle.bin : %v %v", st, err)
	}
	brut, _ := os.ReadFile(filepath.Join(a, "techniciens.json"))
	if strings.Contains(string(brut), base64.StdEncoding.EncodeToString(cleA)) || !strings.Contains(string(brut), `"enveloppe": true`) {
		t.Fatalf("techniciens.json :\n%s", brut)
	}
	if mt, err := essayer(a, "lea", pinLea, "10.0.0.1", t0); err != nil || mt.Action != "entree" {
		t.Fatalf("bon PIN : %+v %v", mt, err)
	}
	if mt, _ := essayer(a, "lea", pinMarc, "10.0.0.1", t0.Add(time.Second)); mt.Action != "refus" {
		t.Fatalf("mauvais PIN : %+v", mt)
	}
	// Le fichier de A copié sur B, qui a sa propre clé.
	b := stocker(listeEnveloppee(t, cleB))
	if err := os.WriteFile(filepath.Join(b, "techniciens.json"), brut, 0o600); err != nil {
		t.Fatal(err)
	}
	if mt, _ := essayer(b, "lea", pinLea, "10.0.0.1", t0); mt.Action != "refus" {
		t.Fatalf("liste copiée sur un autre boîtier : %+v", mt)
	}
	// Sans clé : refus.
	if err := os.Rename(filepath.Join(a, "pin_cle.bin"), filepath.Join(a, "pin_cle.bin.mis-de-cote")); err != nil {
		t.Fatal(err)
	}
	if mt, _ := essayer(a, "lea", pinLea, "10.0.0.2", t0.Add(time.Hour)); mt.Action != "refus" {
		t.Fatalf("sans clé : %+v", mt)
	}
	// Liste d'un hub 0.7 (sans clé) : vérifiée comme avant.
	c := stocker(listeTest(t))
	if mt, err := essayer(c, "lea", pinLea, "10.0.0.1", t0); err != nil || mt.Action != "entree" {
		t.Fatalf("liste sans enveloppe : %+v %v", mt, err)
	}
}

// TestAdresseConnueSousAttaque (recette v1 : 597 essais en 10 min depuis
// 41 adresses) : une adresse qui a déjà réussi une entrée avec cet
// identifiant garde son propre budget hors du compteur par identifiant et
// du plafond global ; Léa y entre pendant l'attaque. Ses échecs comptent
// toujours contre l'identifiant (pas de budget rendu), et le couple reste
// bloqué après echecsAvantBlocage échecs. L'attaquant ne mène pas plus
// d'essais qu'avant.
func TestAdresseConnueSousAttaque(t *testing.T) {
	dossier := dossierTechniciens(t)
	remplacerEmpreinte(t)
	const connue = "192.168.9.9"
	if mt, err := essayer(dossier, "lea", pinLea, connue, t0); err != nil || mt.Action != "entree" {
		t.Fatalf("première entrée : %+v %v", mt, err)
	}
	attaque := func(debut time.Time) int {
		menes := 0
		for i := range 597 {
			quand := debut.Add(time.Duration(i) * 1005 * time.Millisecond)
			if _, err := essayer(dossier, "lea", "000111", fmt.Sprintf("10.0.0.%d", 1+i%41), quand); err == nil {
				menes++
			}
		}
		return menes
	}
	debut := t0.Add(time.Hour)
	if menes := attaque(debut); menes > echecsAvantBlocage+10 {
		t.Fatalf("%d essais menés par l'attaquant en 10 min", menes)
	}
	pendant := debut.Add(10 * time.Minute)
	if _, err := essayer(dossier, "lea", "000111", "10.0.0.1", pendant); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("attaquant non ralenti : %v", err)
	}
	if mt, err := essayer(dossier, "lea", pinLea, connue, pendant); err != nil || mt.Action != "entree" {
		t.Fatalf("adresse connue sous attaque : %+v %v", mt, err)
	}
	// Adresse jamais vue : ralentie comme avant.
	if _, err := essayer(dossier, "lea", pinLea, "192.168.9.10", pendant); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("adresse nouvelle sous attaque : %v", err)
	}
	// Connue pour Léa, pas pour Marc.
	if _, err := essayer(dossier, "marc", "000111", connue, pendant); err != nil {
		t.Fatalf("marc : %v", err)
	}
	// Depuis l'adresse connue, un attaquant (même NAT) n'a que le budget
	// du couple, et ses échecs comptent contre l'identifiant.
	e0, _ := lireEssais(dossier)
	avant := e0.ParIdentifiant["lea"].Echecs
	quand := pendant
	for range echecsAvantBlocage {
		quand = quand.Add(time.Second)
		if _, err := essayer(dossier, "lea", "000111", connue, quand); err != nil {
			t.Fatalf("échec connu : %v", err)
		}
	}
	if _, err := essayer(dossier, "lea", pinLea, connue, quand.Add(time.Second)); !errors.Is(err, ErrTropDEssais) {
		t.Fatalf("couple connu non bloqué : %v", err)
	}
	e1, _ := lireEssais(dossier)
	if e1.ParIdentifiant["lea"].Echecs != avant+echecsAvantBlocage {
		t.Fatalf("échecs de l'adresse connue hors compteur : %d → %d", avant, e1.ParIdentifiant["lea"].Echecs)
	}
}
