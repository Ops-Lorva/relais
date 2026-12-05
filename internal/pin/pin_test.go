package pin

import (
	"bytes"
	"testing"
)

func TestGenererUniforme(t *testing.T) {
	const n = 100000
	var premiers [10]int
	for i := 0; i < n; i++ {
		p, err := Generer()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 8 || !ValideNouveau(p) {
			t.Fatalf("PIN %q : 8 chiffres attendus", p)
		}
		if Trivial(p) {
			t.Fatalf("PIN tiré trivial : %q", p)
		}
		premiers[p[0]-'0']++
	}
	for c, k := range premiers {
		if f := float64(k) / n; f < 0.08 || f > 0.12 {
			t.Errorf("premier chiffre %d : fréquence %.3f hors de [0,08 ; 0,12]", c, f)
		}
	}
}

func TestEmpreinteStable(t *testing.T) {
	p, err := Nouveaux()
	if err != nil {
		t.Fatal(err)
	}
	if p.Algo != "argon2id" || p.Memoire != 19456 || p.Temps != 2 || p.Parallele != 1 || len(p.Sel) != 16 {
		t.Fatalf("paramètres inattendus : %+v", p)
	}
	a, err := Empreinte("583920", p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Empreinte("583920", p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || !Egal(a, b) {
		t.Fatalf("empreintes instables : %x / %x", a, b)
	}
	autre, err := Nouveaux()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(autre.Sel, p.Sel) {
		t.Fatal("deux sels identiques")
	}
	c, err := Empreinte("583920", autre)
	if err != nil {
		t.Fatal(err)
	}
	if Egal(a, c) {
		t.Fatal("même empreinte avec un autre sel")
	}
	if d, _ := Empreinte("583921", p); Egal(a, d) {
		t.Fatal("même empreinte pour un autre PIN")
	}
}

func TestPINInvalide(t *testing.T) {
	p, err := Nouveaux()
	if err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{"", "12345", "12a456", "１２３４５６", "1234567890123"} {
		if Valide(pin) {
			t.Errorf("Valide(%q) = vrai", pin)
		}
		if _, err := Empreinte(pin, p); err == nil {
			t.Errorf("Empreinte(%q) sans erreur", pin)
		}
	}
	for _, pin := range []string{"583920", "583920123456"} {
		if !Valide(pin) {
			t.Errorf("Valide(%q) = faux", pin)
		}
	}
	inconnu := p
	inconnu.Algo = "md5"
	if _, err := Empreinte("583920", inconnu); err == nil {
		t.Error("algorithme inconnu accepté")
	}
}

func TestTrivial(t *testing.T) {
	for _, pin := range []string{"000000", "123456", "987654", "890123", "121212", "123123", "112233", "999999999", "654321"} {
		if !Trivial(pin) {
			t.Errorf("Trivial(%q) = faux", pin)
		}
	}
	for _, pin := range []string{"583920", "274915", "8305617294"} {
		if Trivial(pin) {
			t.Errorf("Trivial(%q) = vrai", pin)
		}
	}
}

func TestEgal(t *testing.T) {
	if !Egal([]byte{1, 2}, []byte{1, 2}) || Egal([]byte{1, 2}, []byte{1, 3}) || Egal([]byte{1}, []byte{1, 2}) {
		t.Fatal("Egal incorrect")
	}
}

func BenchmarkEmpreinte(b *testing.B) {
	p, err := Nouveaux()
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := Empreinte("583920", p); err != nil {
			b.Fatal(err)
		}
	}
}

// TestValideNouveau : un nouveau PIN fait 8 à 12 chiffres (E1 de l'audit
// v1) ; un PIN existant de 6 ou 7 chiffres reste vérifiable (Valide).
func TestValideNouveau(t *testing.T) {
	for _, p := range []string{"583920", "5839201", "", "5839201a", "1234567890123"} {
		if ValideNouveau(p) {
			t.Errorf("ValideNouveau(%q) = vrai", p)
		}
	}
	for _, p := range []string{"58392017", "583920123456"} {
		if !ValideNouveau(p) {
			t.Errorf("ValideNouveau(%q) = faux", p)
		}
	}
	if !Valide("583920") || !Valide("5839201") {
		t.Error("un PIN existant de 6 ou 7 chiffres n'est plus vérifiable")
	}
}

// TestEnvelopper : l'empreinte enveloppée dépend de la clé du boîtier ;
// sans la clé, rien ne se compare (E1 de l'audit v1).
func TestEnvelopper(t *testing.T) {
	e := bytes.Repeat([]byte{7}, 32)
	a, b := bytes.Repeat([]byte{1}, TailleCleBoitier), bytes.Repeat([]byte{2}, TailleCleBoitier)
	if len(Envelopper(a, e)) != 32 || bytes.Equal(Envelopper(a, e), Envelopper(b, e)) || bytes.Equal(Envelopper(a, e), e) {
		t.Fatal("enveloppe indépendante de la clé")
	}
	if !bytes.Equal(Envelopper(a, e), Envelopper(a, append([]byte(nil), e...))) {
		t.Fatal("enveloppe instable")
	}
}
