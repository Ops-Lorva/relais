package maj

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// connecte plugs maj into a client of fake hub base and simulates the
// connection: returns the messages sent to the hub.
func (b *banc) connecte(base string) (*agentclient.Client, chan agentproto.MajEtat) {
	b.t.Helper()
	remplacer(b.t, &periodeEtat, 20*time.Millisecond)
	remplacer(b.t, &delaiPret, 100*time.Millisecond)
	c := &agentclient.Client{Jeton: "jeton-agent"}
	Brancher(c, b.dossier, func() string { return base })
	recus := make(chan agentproto.MajEtat, 32)
	c.SurConnecte(func(m agentproto.Message) error {
		if m.Type != agentproto.TMajEtat {
			b.t.Errorf("message %s envoyé", m.Type)
		}
		var e agentproto.MajEtat
		if err := m.Lire(&e); err != nil {
			b.t.Error(err)
		}
		recus <- e
		return nil
	})
	return c, recus
}

// attendre returns the first maj.etat with state etat.
func attendre(t *testing.T, recus chan agentproto.MajEtat, etat string) agentproto.MajEtat {
	t.Helper()
	fin := time.After(5 * time.Second)
	for {
		select {
		case e := <-recus:
			if e.Etat == etat {
				return e
			}
		case <-fin:
			t.Fatalf("maj.etat %s jamais envoyé", etat)
		}
	}
}

// fauxHub serves GET /agent/v1/updates/9 (agent token); returns the
// /agent/v1 base and the number of downloads.
func fauxHub(t *testing.T, contenu []byte) (string, *atomic.Int32) {
	t.Helper()
	n := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jeton-agent" {
			http.Error(w, "jeton", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/agent/v1/updates/9" {
			http.NotFound(w, r)
			return
		}
		n.Add(1)
		w.Write(contenu)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/agent/v1", n
}

func gerer(t *testing.T, c *agentclient.Client, m agentproto.MajAgent) {
	t.Helper()
	msg, err := agentproto.Nouveau(agentproto.TMajAgent, m)
	if err != nil {
		t.Fatal(err)
	}
	g := c.Gestionnaires[agentproto.TMajAgent]
	if g == nil {
		t.Fatal("maj.agent non branché")
	}
	if err := g(msg); err != nil {
		t.Fatal(err)
	}
}

func (b *banc) demandeEcrite() (demande, bool) {
	var d demande
	j, err := os.ReadFile(filepath.Join(b.dossier, Dossier, FichierDemande))
	if err != nil {
		return d, false
	}
	return d, json.Unmarshal(j, &d) == nil
}

func TestTelechargementVerifie(t *testing.T) {
	c := contenuPaquet("0.5.1")
	t.Run("vérifié, déposé, demande écrite", func(t *testing.T) {
		b := nouveauBanc(t)
		base, _ := fauxHub(t, c)
		cl, recus := b.connecte(base)
		gerer(t, cl, b.maj(9, "0.5.1", c))
		if e := attendre(t, recus, agentproto.MajTelecharge); e.ID != 9 || e.Version != "0.5.0" {
			t.Errorf("maj.etat = %+v", e)
		}
		d, ok := b.demandeEcrite()
		if !ok || d.ID != 9 || d.Version != "0.5.1" || d.SHA256 != empreinte(c) {
			t.Errorf("demande = %+v (%v)", d, ok)
		}
		if p, _ := os.ReadFile(b.paquetDepose("0.5.1")); !bytes.Equal(p, c) {
			t.Errorf("paquet déposé = %q", p)
		}
	})
	refus := func(t *testing.T, b *banc, base string, m agentproto.MajAgent) {
		t.Helper()
		cl, recus := b.connecte(base)
		gerer(t, cl, m)
		if e := attendre(t, recus, agentproto.MajErreur); e.ID != 9 || e.Raison == "" {
			t.Errorf("maj.etat = %+v", e)
		}
		if _, ok := b.demandeEcrite(); ok {
			t.Error("demande écrite")
		}
		if _, err := os.Lstat(b.paquetDepose("0.5.1")); err == nil {
			t.Error("paquet déposé")
		}
	}
	t.Run("paquet altéré par le hub", func(t *testing.T) {
		b := nouveauBanc(t)
		base, _ := fauxHub(t, append(bytes.Clone(c), 'x'))
		refus(t, b, base, b.maj(9, "0.5.1", c))
	})
	t.Run("clé hors de confiance.json", func(t *testing.T) {
		b := nouveauBanc(t)
		base, _ := fauxHub(t, c)
		_, autre, _ := signature.Generer()
		refus(t, b, base, majSignee(autre, 9, "0.5.1", c))
	})
	t.Run("charge d'une autre architecture", func(t *testing.T) {
		b := nouveauBanc(t)
		base, _ := fauxHub(t, c)
		m := b.maj(9, "0.5.1", c)
		m.Arch = "armhf"
		refus(t, b, base, m)
	})
	t.Run("introuvable sur le hub", func(t *testing.T) {
		b := nouveauBanc(t)
		base, _ := fauxHub(t, c)
		m := b.maj(9, "0.5.1", c)
		m.ID = 10
		cl, recus := b.connecte(base)
		gerer(t, cl, m)
		if e := attendre(t, recus, agentproto.MajErreur); e.ID != 10 {
			t.Errorf("maj.etat = %+v", e)
		}
	})
	t.Run("déjà en cours d'application : rien de retéléchargé", func(t *testing.T) {
		b := nouveauBanc(t)
		base, n := fauxHub(t, c)
		ecrireJSON(t, filepath.Join(b.dossier, Dossier, fichierEtat), etatMaj{
			MajEtat: agentproto.MajEtat{ID: 9, Etat: agentproto.MajApplique, Version: "0.5.0"}, Heure: time.Now().Unix()})
		cl, recus := b.connecte(base)
		gerer(t, cl, b.maj(9, "0.5.1", c))
		attendre(t, recus, agentproto.MajApplique)
		time.Sleep(100 * time.Millisecond)
		if n.Load() != 0 {
			t.Errorf("%d téléchargements", n.Load())
		}
	})
	t.Run("version déjà en place : ok sans téléchargement", func(t *testing.T) {
		b := nouveauBanc(t)
		base, n := fauxHub(t, c)
		cl, recus := b.connecte(base)
		gerer(t, cl, b.maj(9, "0.5.0", c))
		if e := attendre(t, recus, agentproto.MajOK); e.ID != 9 || e.Version != "0.5.0" {
			t.Errorf("maj.etat = %+v", e)
		}
		if n.Load() != 0 {
			t.Errorf("%d téléchargements", n.Load())
		}
	})
}

func TestEtatRelaye(t *testing.T) {
	b := nouveauBanc(t)
	chemin := filepath.Join(b.dossier, Dossier, fichierEtat)
	ecrireJSON(t, chemin, etatMaj{MajEtat: agentproto.MajEtat{ID: 9, Etat: agentproto.MajApplique, Version: "0.5.0"}, Lien: true})
	cl, recus := b.connecte("http://127.0.0.1:1/agent/v1")
	attendre(t, recus, agentproto.MajApplique)
	// The root helper writes the result: sent without waiting for a
	// connection.
	ecrireJSON(t, chemin, etatMaj{MajEtat: agentproto.MajEtat{ID: 9, Etat: agentproto.MajRetour, Version: "0.5.0", Raison: "pas sain"}})
	if e := attendre(t, recus, agentproto.MajRetour); e.ID != 9 || e.Raison != "pas sain" {
		t.Errorf("maj.etat = %+v", e)
	}
	// Reconnection: sent again (the hub ignores an identical state).
	recus2 := make(chan agentproto.MajEtat, 8)
	cl.SurConnecte(func(m agentproto.Message) error {
		var e agentproto.MajEtat
		m.Lire(&e)
		recus2 <- e
		return nil
	})
	attendre(t, recus2, agentproto.MajRetour)
}
