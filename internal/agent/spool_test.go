package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func evenement(t *testing.T, identifiant string) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(agentproto.TTechnicien, agentproto.ModeTechnicien{Identifiant: identifiant, Action: "refus"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func identifiantDe(t *testing.T, m agentproto.Message) string {
	t.Helper()
	var mt agentproto.ModeTechnicien
	if err := m.Lire(&mt); err != nil {
		t.Fatal(err)
	}
	return mt.Identifiant
}

func TestFileHorsLigne(t *testing.T) {
	dossier := t.TempDir()
	s, err := OuvrirSpool(dossier)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := s.Ajouter(evenement(t, id)); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := os.Stat(filepath.Join(dossier, "evenements.jsonl")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("evenements.jsonl : %v %v", st, err)
	}

	// Offline: nothing goes out, nothing advances.
	horsLigne := errors.New("hors ligne")
	if err := s.Vider(func(agentproto.Message) error { return horsLigne }); !errors.Is(err, horsLigne) {
		t.Fatalf("Vider hors ligne : %v", err)
	}
	// Cut at the second: the first went out, the second will go again.
	var envoyes []string
	n := 0
	err = s.Vider(func(m agentproto.Message) error {
		n++
		if n == 2 {
			return horsLigne
		}
		envoyes = append(envoyes, identifiantDe(t, m))
		return nil
	})
	if !errors.Is(err, horsLigne) || strings.Join(envoyes, "") != "a" {
		t.Fatalf("coupure : %v %v", envoyes, err)
	}

	// Restart: new queue on the same folder.
	s2, err := OuvrirSpool(dossier)
	if err != nil {
		t.Fatal(err)
	}
	envoyes = nil
	envoyer := func(m agentproto.Message) error { envoyes = append(envoyes, identifiantDe(t, m)); return nil }
	if err := s2.Vider(envoyer); err != nil {
		t.Fatal(err)
	}
	if strings.Join(envoyes, "") != "bc" {
		t.Fatalf("après redémarrage : %v", envoyes)
	}
	pos, _ := os.ReadFile(filepath.Join(dossier, "evenements.pos"))
	st, _ := os.Stat(filepath.Join(dossier, "evenements.jsonl"))
	if strings.TrimSpace(string(pos)) == "0" || strings.TrimSpace(string(pos)) != itoa(st.Size()) {
		t.Fatalf("pos %q, taille %d", pos, st.Size())
	}
	envoyes = nil
	s2.Ajouter(evenement(t, "d"))
	if err := s2.Vider(envoyer); err != nil || strings.Join(envoyes, "") != "d" {
		t.Fatalf("après ajout : %v %v", envoyes, err)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestSpoolRotation(t *testing.T) {
	dossier := t.TempDir()
	s, _ := OuvrirSpool(dossier)
	gros := strings.Repeat("x", 200<<10)
	for i := range 6 {
		m, _ := agentproto.Nouveau(agentproto.TTechnicien, agentproto.ModeTechnicien{Identifiant: string(rune('a' + i)), Nom: gros})
		if err := s.Ajouter(m); err != nil {
			t.Fatal(err)
		}
	}
	// As long as not everything has gone out, nothing is renamed.
	n := 0
	s.Vider(func(agentproto.Message) error {
		n++
		if n > 3 {
			return errors.New("coupure")
		}
		return nil
	})
	if anciens, _ := filepath.Glob(filepath.Join(dossier, "evenements-*.jsonl")); len(anciens) != 0 {
		t.Fatalf("renommé avant envoi complet : %v", anciens)
	}
	if err := s.Vider(func(agentproto.Message) error { return nil }); err != nil {
		t.Fatal(err)
	}
	anciens, _ := filepath.Glob(filepath.Join(dossier, "evenements-*.jsonl"))
	if len(anciens) != 1 {
		t.Fatalf("archives : %v", anciens)
	}
	if err := s.Ajouter(evenement(t, "z")); err != nil {
		t.Fatal(err)
	}
	var envoyes []string
	if err := s.Vider(func(m agentproto.Message) error { envoyes = append(envoyes, identifiantDe(t, m)); return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(envoyes, "") != "z" {
		t.Fatalf("après rotation : %v", envoyes)
	}
}
