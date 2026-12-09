package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/fido"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// brancher fait comme si la fausse clé a était branchée sur le boîtier.
func brancher(t *testing.T, a func() fido.Appareil) {
	t.Helper()
	cheminsCles = func() []string {
		if a == nil {
			return nil
		}
		return []string{"/dev/hidraw0"}
	}
	ouvrirCle = func(string) (fido.Appareil, error) { return a(), nil }
	t.Cleanup(func() { cheminsCles, ouvrirCle = fido.Chemins, fido.Ouvrir })
}

// TestEntrerParCle : la clé de Marc, branchée et touchée, ouvre le mode
// technicien à Marc ; une clé qui n'est celle de personne est refusée et
// le refus part au hub ; sans clé, rien ne part.
func TestEntrerParCle(t *testing.T) {
	const rp = "relais.example.test"
	dossier := t.TempDir()
	cle, appareil := fido.NouvelleFausse(rp, true)
	deMarc := cle.Ajouter("cle-de-marc")
	l := listeTest(t)
	l.RP = rp
	l.Liste[1].Cles = []agentproto.CleSecurite{{ID: base64.StdEncoding.EncodeToString(deMarc.ID), Publique: base64.StdEncoding.EncodeToString(deMarc.Publique)}}
	tt, err := ChargerTechniciens(dossier)
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.Stocker(l); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	brancher(t, nil)
	if CleBranchee() {
		t.Error("clé vue sans clé")
	}
	if _, err := EntrerParCle(ctx, dossier, "web", time.Unix(1796227200, 0)); !errors.Is(err, ErrCleAbsente) {
		t.Errorf("sans clé : %v", err)
	}
	if f := fileDe(t, dossier); len(f) != 0 {
		t.Fatalf("file sans clé : %+v", f)
	}

	brancher(t, func() fido.Appareil { return appareil })
	mt, err := EntrerParCle(ctx, dossier, "web", time.Unix(1796227200, 0))
	if err != nil || mt.Action != "entree" || mt.UtilisateurID != 9 || mt.Identifiant != "marc" || mt.Nom != "Marc" || mt.Moyen != "cle" || mt.Origine != "web" {
		t.Fatalf("clé de Marc : %+v %v", mt, err)
	}
	if f := fileDe(t, dossier); len(f) != 1 || f[0] != mt {
		t.Errorf("file : %+v", f)
	}

	_, etrangere := fido.NouvelleFausse(rp, true)
	brancher(t, func() fido.Appareil { return etrangere })
	if _, err := EntrerParCle(ctx, dossier, "web", time.Unix(1796227300, 0)); !errors.Is(err, ErrCleRefusee) {
		t.Errorf("clé étrangère : %v", err)
	}
	if f := fileDe(t, dossier); len(f) != 1 || f[0].Action != "refus" || f[0].Moyen != "cle" || f[0].UtilisateurID != 0 {
		t.Errorf("file après refus : %+v", f)
	}
}
