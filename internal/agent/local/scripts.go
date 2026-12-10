package local

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Scripts engine through the socket (SSH menu): "scripts.*" operations.
// The identity comes from the socket, never from the request: a start
// through the socket is a technician start, origin ssh, in the name of
// x.id.

type (
	argsScriptsLister  struct{ Technicien bool }
	argsScriptsLancer  struct{ Demande scripts.Demande }
	argsScriptsValeurs struct {
		Slug, Version, Champ string
	}
	argsScriptsCle struct{ Empreinte string }
)

// trameExecution is a step or a line of a followed execution, or its
// end.
type trameExecution struct {
	E   *agentproto.ExecutionEtat `json:"e,omitempty"`
	L   *string                   `json:"l,omitempty"`
	Fin *agentproto.ExecutionFin  `json:"fin,omitempty"`
}

// moteurOuVide returns m, or the missing engine.
func moteurOuVide(m scripts.Moteur) scripts.Moteur {
	if m == nil {
		return scripts.Indisponible{}
	}
	return m
}

func (x *connexion) scripts(op string, q requete) error {
	m := x.s.Scripts()
	switch op {
	case "lister":
		a, err := args[argsScriptsLister](q)
		if err != nil {
			return err
		}
		return x.repondre(m.Lister(a.Technicien), nil)
	case "lancer":
		a, err := args[argsScriptsLancer](q)
		if err != nil {
			return err
		}
		d := a.Demande
		d.UtilisateurID, d.Identifiant, d.Origine, d.Technicien = x.id.UtilisateurID, x.id.Identifiant, agentproto.OrigineSSH, true
		id, err := m.Lancer(x.ctx, d)
		return x.repondre(id, err)
	case "suivre":
		a, err := args[argsNom](q)
		if err != nil {
			return err
		}
		etapes, lignes, fin, err := m.Suivre(a.Nom)
		if err != nil {
			return err
		}
		if err := x.repondre(nil, nil); err != nil {
			return nil
		}
		for etapes != nil || lignes != nil {
			var tr trameExecution
			select {
			case e, ok := <-etapes:
				if !ok {
					etapes = nil
					continue
				}
				tr.E = &e
			case l, ok := <-lignes:
				if !ok {
					lignes = nil
					continue
				}
				tr.L = &l
			}
			if ecrireLigne(x.c, tr) != nil {
				return nil
			}
		}
		f := fin()
		ecrireLigne(x.c, trameExecution{Fin: &f})
		return nil
	case "annuler":
		a, err := args[argsNom](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, m.Annuler(a.Nom))
	case "historique":
		return x.repondre(m.Historique(), nil)
	case "valeurs":
		a, err := args[argsScriptsValeurs](q)
		if err != nil {
			return err
		}
		v, err := m.Valeurs(x.ctx, a.Slug, a.Version, a.Champ)
		return x.repondre(v, err)
	case "deposer":
		s, err := m.DeposerLocal(x.id.Identifiant, x.r)
		return x.repondre(s, err)
	case "cles":
		return x.repondre(m.ClesEnAttente(), nil)
	case "accepter_cle":
		a, err := args[argsScriptsCle](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, m.AccepterCle(x.id.Identifiant, a.Empreinte))
	}
	return fmt.Errorf("opération inconnue %q", q.Op)
}

// scriptsDistants is the scripts engine as seen through the socket.
type scriptsDistants struct{ c *client }

var _ scripts.Moteur = scriptsDistants{}

func (s scriptsDistants) Lister(technicien bool) []scripts.Script {
	var l []scripts.Script
	s.c.appeler(context.Background(), "scripts.lister", argsScriptsLister{technicien}, &l)
	return l
}

func (s scriptsDistants) Lancer(ctx context.Context, d scripts.Demande) (string, error) {
	var id string
	return id, s.c.appeler(ctx, "scripts.lancer", argsScriptsLancer{d}, &id)
}

func (s scriptsDistants) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	conn, r, err := s.c.ouvrir(context.Background(), "scripts.suivre", argsNom{id}, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	etapes, lignes := make(chan agentproto.ExecutionEtat), make(chan string)
	var fin agentproto.ExecutionFin
	go func() {
		defer close(lignes)
		defer close(etapes)
		defer conn.Close()
		for {
			var tr trameExecution
			if lireLigne(r, &tr) != nil {
				return
			}
			switch {
			case tr.Fin != nil:
				fin = *tr.Fin
				return
			case tr.E != nil:
				etapes <- *tr.E
			case tr.L != nil:
				lignes <- *tr.L
			}
		}
	}()
	// The end is read once both channels are closed.
	return etapes, lignes, func() agentproto.ExecutionFin { return fin }, nil
}

func (s scriptsDistants) Annuler(id string) error {
	return s.c.appeler(context.Background(), "scripts.annuler", argsNom{id}, nil)
}

func (s scriptsDistants) Historique() []agentproto.ExecutionLocale {
	var l []agentproto.ExecutionLocale
	s.c.appeler(context.Background(), "scripts.historique", nil, &l)
	return l
}

func (s scriptsDistants) Valeurs(ctx context.Context, slug, version, champ string) ([]json.RawMessage, error) {
	var v []json.RawMessage
	return v, s.c.appeler(ctx, "scripts.valeurs", argsScriptsValeurs{slug, version, champ}, &v)
}

// DeposerLocal sends the archive after the request, like
// deposer_fichier; the identifier is the socket's.
func (s scriptsDistants) DeposerLocal(_ string, zip io.Reader) (scripts.Script, error) {
	var d net.Dialer
	nc, err := d.DialContext(context.Background(), "unix", s.c.chemin)
	if err != nil {
		return scripts.Script{}, err
	}
	conn := nc.(*net.UnixConn)
	defer conn.Close()
	if err := ecrireLigne(conn, requete{Op: "scripts.deposer"}); err != nil {
		return scripts.Script{}, err
	}
	_, errCopie := io.Copy(conn, zip)
	conn.CloseWrite()
	var sc scripts.Script
	if err := lireReponse(bufio.NewReader(conn), &sc); err != nil {
		return scripts.Script{}, err
	}
	if errCopie != nil {
		return scripts.Script{}, errCopie
	}
	return sc, nil
}

func (s scriptsDistants) ClesEnAttente() []scripts.Cle {
	var l []scripts.Cle
	s.c.appeler(context.Background(), "scripts.cles", nil, &l)
	return l
}

func (s scriptsDistants) AccepterCle(_ string, empreinte string) error {
	return s.c.appeler(context.Background(), "scripts.accepter_cle", argsScriptsCle{empreinte}, nil)
}
