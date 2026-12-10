package maj

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// pret listens on the agent's local socket and web page; web false: no
// web page.
func (b *banc) pret(web bool) {
	b.t.Helper()
	d, err := os.MkdirTemp("", "sock")
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { os.RemoveAll(d) })
	s, err := net.Listen("unix", filepath.Join(d, "agent.sock"))
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { s.Close() })
	remplacer(b.t, &cheminSocket, s.Addr().String())
	remplacer(b.t, &adresseWeb, "127.0.0.1:1")
	if web {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			b.t.Fatal(err)
		}
		b.t.Cleanup(func() { l.Close() })
		remplacer(b.t, &adresseWeb, l.Addr().String())
	}
}

// sainEcrit returns the content of the healthy file, if it exists.
func (b *banc) sainEcrit() (sain, bool) {
	var s sain
	j, err := os.ReadFile(b.sain)
	if err != nil {
		return s, false
	}
	return s, json.Unmarshal(j, &s) == nil
}

func (b *banc) attendreSain() sain {
	b.t.Helper()
	for fin := time.Now().Add(5 * time.Second); time.Now().Before(fin); time.Sleep(10 * time.Millisecond) {
		if s, ok := b.sainEcrit(); ok {
			return s
		}
	}
	b.t.Fatal("sain jamais écrit")
	return sain{}
}

func TestSainQuandPret(t *testing.T) {
	t.Run("socket et page web prêtes", func(t *testing.T) {
		b := nouveauBanc(t)
		b.pret(true)
		avant := time.Now().Unix()
		if err := ecrireSainQuandPret(context.Background()); err != nil {
			t.Fatal(err)
		}
		if s, ok := b.sainEcrit(); !ok || s.Version != "0.5.0" || s.Heure < avant {
			t.Errorf("sain = %+v (%v)", s, ok)
		}
	})
	t.Run("page web absente : rien d'écrit", func(t *testing.T) {
		b := nouveauBanc(t)
		b.pret(false)
		remplacer(t, &delaiPret, 200*time.Millisecond)
		if err := ecrireSainQuandPret(context.Background()); err == nil {
			t.Fatal("sain sans page web")
		}
		if _, ok := b.sainEcrit(); ok {
			t.Error("sain écrit")
		}
	})
	t.Run("connecté avant la mise à jour : attend le hub", func(t *testing.T) {
		b := nouveauBanc(t)
		b.pret(true)
		ecrireJSON(t, filepath.Join(b.dossier, Dossier, fichierEtat), etatMaj{
			MajEtat: agentproto.MajEtat{ID: 9, Etat: agentproto.MajApplique, Version: "0.5.0"}, Lien: true})
		remplacer(t, &periodeEtat, 20*time.Millisecond)
		c := &agentclient.Client{}
		Brancher(c, b.dossier, func() string { return "" })
		time.Sleep(300 * time.Millisecond)
		if _, ok := b.sainEcrit(); ok {
			t.Fatal("sain écrit avant la connexion au hub")
		}
		c.SurConnecte(func(agentproto.Message) error { return nil })
		b.attendreSain()
	})
	t.Run("pas de lien attendu : sain dès que prêt", func(t *testing.T) {
		b := nouveauBanc(t)
		b.pret(true)
		c := &agentclient.Client{}
		Brancher(c, b.dossier, func() string { return "" })
		b.attendreSain()
	})
}
