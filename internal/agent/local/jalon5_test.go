package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestScriptsSansMoteur: without a scripts engine (stub, or missing
// component), the service, the fake and the socket return an empty
// engine that runs nothing; the engine's errors cross the socket.
func TestScriptsSansMoteur(t *testing.T) {
	svc := Nouveau(Composants{Dossier: t.TempDir()})
	for nom, s := range map[string]Service{"service": svc, "faux": &Faux{}, "socket": parLaSocket(t, svc)} {
		m := s.Scripts()
		if m == nil {
			t.Fatalf("%s : moteur nil", nom)
		}
		if l := m.Lister(true); len(l) != 0 {
			t.Errorf("%s : %v", nom, l)
		}
		if _, err := m.Lancer(context.Background(), scripts.Demande{Slug: "diagnostic", Version: "1.0.0", Technicien: true}); !errors.Is(err, scripts.ErrIndisponible) {
			t.Errorf("%s : Lancer %v", nom, err)
		}
		if err := m.AccepterCle("lea", "SHA256:x"); !errors.Is(err, scripts.ErrInconnu) {
			t.Errorf("%s : AccepterCle %v", nom, err)
		}
		if len(m.ClesEnAttente()) != 0 || len(m.Historique()) != 0 {
			t.Errorf("%s : clés ou historique", nom)
		}
	}
}

// moteurTest records the calls received through the socket.
type moteurTest struct {
	scripts.Indisponible
	demande        scripts.Demande
	depot, accepte string
	contenu        []byte
}

func (m *moteurTest) Lister(technicien bool) []scripts.Script {
	if !technicien {
		return nil
	}
	return []scripts.Script{{Slug: "diagnostic", Version: "1.0.0", Public: "client"}}
}

func (m *moteurTest) Lancer(_ context.Context, d scripts.Demande) (string, error) {
	m.demande = d
	return "l-1", nil
}

func (m *moteurTest) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	if id != "l-1" {
		return nil, nil, nil, scripts.ErrInconnu
	}
	e, l := make(chan agentproto.ExecutionEtat, 1), make(chan string, 1)
	e <- agentproto.ExecutionEtat{ID: id, Etape: 1, Statut: agentproto.StatutOK}
	l <- "Switch#"
	close(e)
	close(l)
	return e, l, func() agentproto.ExecutionFin { return agentproto.ExecutionFin{ID: id, Code: 0, Fin: 2} }, nil
}

func (m *moteurTest) DeposerLocal(identifiant string, zip io.Reader) (scripts.Script, error) {
	m.depot = identifiant
	m.contenu, _ = io.ReadAll(zip)
	return scripts.Script{Slug: "perso", Local: true, Public: "technicien"}, nil
}

func (m *moteurTest) AccepterCle(identifiant, empreinte string) error {
	m.accepte = identifiant + " " + empreinte
	return nil
}

// TestScriptsParLaSocket: the menu starts, follows, uploads and accepts a
// key through the socket; the identity and the origin are those of the
// socket, not those of the request.
func TestScriptsParLaSocket(t *testing.T) {
	m := &moteurTest{}
	c := parLaSocket(t, &Faux{LesScripts: m}).Scripts()
	if l := c.Lister(true); len(l) != 1 || l[0].Slug != "diagnostic" {
		t.Fatalf("Lister %v", l)
	}
	id, err := c.Lancer(context.Background(), scripts.Demande{Slug: "diagnostic", Version: "1.0.0", Identifiant: "usurpe", UtilisateurID: 99,
		Origine: agentproto.OrigineHub, Params: map[string]string{"port": "console1"}, Secrets: map[string]string{"RELAIS_PARAM_MDP": "s"}})
	if err != nil || id != "l-1" {
		t.Fatalf("Lancer %q %v", id, err)
	}
	d := m.demande
	if d.Identifiant != CompteTech || d.UtilisateurID != 0 || d.Origine != agentproto.OrigineSSH || !d.Technicien ||
		d.Params["port"] != "console1" || d.Secrets["RELAIS_PARAM_MDP"] != "s" {
		t.Fatalf("demande reçue %+v", d)
	}
	etapes, lignes, fin, err := c.Suivre("l-1")
	if err != nil {
		t.Fatal(err)
	}
	var ne, nl int
	for etapes != nil || lignes != nil {
		select {
		case _, ok := <-etapes:
			if !ok {
				etapes = nil
				continue
			}
			ne++
		case _, ok := <-lignes:
			if !ok {
				lignes = nil
				continue
			}
			nl++
		}
	}
	if ne != 1 || nl != 1 || fin().Fin != 2 {
		t.Fatalf("suivi : %d étapes, %d lignes, fin %+v", ne, nl, fin())
	}
	if _, _, _, err := c.Suivre("x"); !errors.Is(err, scripts.ErrInconnu) {
		t.Fatalf("Suivre inconnu : %v", err)
	}
	if s, err := c.DeposerLocal("usurpe", strings.NewReader("PK zip")); err != nil || !s.Local || m.depot != CompteTech || string(m.contenu) != "PK zip" {
		t.Fatalf("dépôt %+v %v %q %q", s, err, m.depot, m.contenu)
	}
	if err := c.AccepterCle("usurpe", "SHA256:abc"); err != nil || m.accepte != CompteTech+" SHA256:abc" {
		t.Fatalf("clé %q %v", m.accepte, err)
	}
}

// moteurDemandeInvalide refuses every request (malformed connection).
type moteurDemandeInvalide struct{ scripts.Indisponible }

func (moteurDemandeInvalide) Lancer(context.Context, scripts.Demande) (string, error) {
	return "", fmt.Errorf("%w : connexion %q", scripts.ErrDemande, "ssh:;")
}

// TestDemandeInvalideParLaSocket: a malformed request stays recognisable
// (scripts.ErrDemande) on the other side of the socket.
func TestDemandeInvalideParLaSocket(t *testing.T) {
	c := parLaSocket(t, &Faux{LesScripts: moteurDemandeInvalide{}}).Scripts()
	_, err := c.Lancer(context.Background(), scripts.Demande{Slug: "diagnostic", Version: "1.0.0", Connexion: "ssh:;"})
	if !errors.Is(err, scripts.ErrDemande) || !strings.Contains(err.Error(), "ssh:;") {
		t.Fatalf("%v", err)
	}
}
