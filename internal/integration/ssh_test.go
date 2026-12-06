package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/connexions"
)

// Équipement SSH du test : adresse déclarée sur le boîtier, et identifiant
// du coffre qui l'ouvre.
const (
	adresseSSHJ7 = "10.1.10.1"
	userSSHJ7    = "admin"
	mdpSSHJ7     = "mdp-equipement-Wq4"
)

// sshdJ7 est un équipement SSH local : mot de passe mdpSSHJ7, invite
// « rtr-wan-01# » à chaque retour chariot.
type sshdJ7 struct {
	ln  net.Listener
	cle ssh.Signer

	mu   sync.Mutex
	recu strings.Builder
	mdps int
}

func lancerSSHDJ7(t *testing.T) *sshdJ7 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	cle, _ := ssh.NewSignerFromKey(priv)
	s := &sshdJ7{ln: ln, cle: cle}
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, mdp []byte) (*ssh.Permissions, error) {
		s.mu.Lock()
		s.mdps++
		s.mu.Unlock()
		if m.User() == userSSHJ7 && string(mdp) == mdpSSHJ7 {
			return nil, nil
		}
		return nil, errors.New("refusé")
	}}
	cfg.AddHostKey(cle)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.servir(c, cfg)
		}
	}()
	return s
}

func (s *sshdJ7) servir(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, requetes, err := nch.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range requetes {
				r.Reply(r.Type == "pty-req" || r.Type == "shell", nil)
			}
		}()
		go func() {
			defer ch.Close()
			io.WriteString(ch, "\r\nrtr-wan-01#")
			b := make([]byte, 256)
			for {
				n, err := ch.Read(b)
				if err != nil {
					return
				}
				s.mu.Lock()
				s.recu.Write(b[:n])
				s.mu.Unlock()
				ch.Write(b[:n])
				if strings.Contains(string(b[:n]), "\r") {
					io.WriteString(ch, "\r\nrtr-wan-01#")
				}
			}
		}()
	}
}

func (s *sshdJ7) etat() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recu.String(), s.mdps
}

// fournisseurEquipement est le vrai fournisseur de l'agent ; seul un flux
// tcp vers l'adresse de l'équipement du test, validée comme le fait
// l'agent (agentproto.CibleValide), mène au sshd local en service :
// l'adresse privée de l'équipement n'existe pas sur ce poste.
type fournisseurEquipement struct {
	*agent.Fournisseur
	sshd *atomic.Pointer[sshdJ7]
}

func (f fournisseurEquipement) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if o.Type != agentproto.TypeTCP || o.Cible != adresseSSHJ7+":22" {
		return f.Fournisseur.Ouvrir(ctx, o)
	}
	if !agentproto.CibleValide(o.Cible) {
		return nil, agent.ErrCibleRefusee
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", f.sshd.Load().ln.Addr().String())
	if err != nil {
		return nil, err
	}
	return fluxTCPTest{c}, nil
}

// ouvrirSSH ouvre le terminal SSH de l'adresse dans le navigateur, élevé ;
// identifiant 0 : saisie à la main.
func (n *navigateur) ouvrirSSH(boitierID int64, adresse string, identifiant int64) (*terminal, *http.Response, error) {
	q := url.Values{"device": {fmt.Sprint(boitierID)}, "type": {"ssh"}, "address": {adresse}, "cols": {"80"}, "rows": {"24"}}
	if identifiant != 0 {
		q.Set("credential", fmt.Sprint(identifiant))
	}
	ctx, annuler := context.WithTimeout(context.Background(), delaiEtape)
	defer annuler()
	ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(n.base, "http")+"/ws/terminal?"+q.Encode(),
		&websocket.DialOptions{HTTPClient: n.client, Subprotocols: []string{"relais", "relais.elevation." + n.elever()}})
	if err != nil {
		return nil, res, err
	}
	tm := &terminal{t: n.t, ws: ws, lu: make(chan struct{}, 1)}
	n.t.Cleanup(func() { ws.CloseNow() })
	go tm.lire()
	return tm, res, nil
}

// TestBoutEnBoutSSH : hub, vrai agent et équipement SSH. Le technicien du
// site déclare l'adresse, ouvre le terminal SSH avec un identifiant du
// site, tape, ferme ; la session se relit et figure à l'historique. Un
// technicien d'un autre site et une adresse non déclarée sont refusés.
// L'équipement change de clé d'hôte : bloqué jusqu'à l'acceptation par
// l'admin.
func TestBoutEnBoutSSH(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	autre := creerSite(t, admin, "Cabinet Est")
	lea := creerTechnicien(t, h, admin, "Lea", site)
	marc := creerTechnicien(t, h, admin, "Marc", autre)

	var sshd atomic.Pointer[sshdJ7]
	sshd.Store(lancerSSHDJ7(t))
	a := lancerAgentAvec(t, h.URL, codeAppairage(t, admin, "Relais-SSH", site), func(f *agent.Fournisseur) agentclient.Fournisseur {
		return fournisseurEquipement{Fournisseur: f, sshd: &sshd}
	})
	id := a.Rep.BoitierID
	attendre(t, "boîtier en ligne", func() bool { return h.P.EnLigne(id) })

	// Déclarer une adresse SSH : droit adresses.gerer ou ssh.libre (M1 de
	// l'audit v1). Le groupe Technicien de ce test n'a pas ssh.libre.
	if _, err := h.D.DB.Exec(`UPDATE groupe_droits SET retire_le = 1 WHERE groupe_id = 2 AND droit = 'ssh.libre'`); err != nil {
		t.Fatal(err)
	}
	exiger(t, "adresse déclarée par un technicien", lea.post(fmt.Sprintf("/devices/%d/connections/ssh", id), url.Values{"adresse": {adresseSSHJ7},
		"elevation": {lea.elever()}}), http.StatusForbidden)
	exiger(t, "adresse déclarée", admin.post(fmt.Sprintf("/devices/%d/connections/ssh", id), url.Values{"adresse": {adresseSSHJ7},
		"elevation": {admin.elever()}}), http.StatusSeeOther)
	exiger(t, "identifiant du coffre", admin.post(fmt.Sprintf("/sites/%d/credentials/new", site), url.Values{"nom": {"Accès équipement"},
		"utilisateur": {userSSHJ7}, "mdp": {mdpSSHJ7}, "elevation": {admin.elever()}}), http.StatusSeeOther)
	var coffre int64
	if err := h.D.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Accès équipement'`).Scan(&coffre); err != nil {
		t.Fatal(err)
	}
	page := exiger(t, "onglet Terminal", lea.get(fmt.Sprintf("/devices/%d/terminal?c=ssh%%3A%s", id, adresseSSHJ7)), http.StatusOK)
	if !strings.Contains(page.Corps, `data-ssh="`+adresseSSHJ7+`"`) || !strings.Contains(page.Corps, "Accès équipement") || strings.Contains(page.Corps, mdpSSHJ7) {
		t.Fatal("onglet Terminal de l'adresse SSH")
	}

	tm, _, err := lea.ouvrirSSH(id, adresseSSHJ7, coffre)
	if err != nil {
		t.Fatalf("terminal SSH : %v", err)
	}
	attendre(t, "invite de l'équipement", func() bool { return strings.Contains(tm.Sortie(), "rtr-wan-01#") })
	tm.taper("show clock\r")
	attendre(t, "commande reçue", func() bool { recu, _ := sshd.Load().etat(); return strings.Contains(recu, "show clock\r") })
	tm.fermer()
	session := sessionClose(t, h.D, id)
	var typ, port string
	h.D.DB.QueryRow(`SELECT type, port_id FROM sessions_terminal WHERE id = ?`, session).Scan(&typ, &port)
	if typ != "ssh" || port != "ssh:"+adresseSSHJ7 {
		t.Fatalf("session %q %q", typ, port)
	}
	exiger(t, "relecture", lea.get(fmt.Sprintf("/sessions/%d", session)), http.StatusOK)
	if cast := exiger(t, "enregistrement", lea.get(fmt.Sprintf("/sessions/%d/cast", session)), http.StatusOK); !strings.Contains(cast.Corps, "rtr-wan-01#") || strings.Contains(cast.Corps, mdpSSHJ7) {
		t.Fatal("enregistrement de la session SSH")
	}
	hist := exiger(t, "historique", lea.get(fmt.Sprintf("/devices/%d/history", id)), http.StatusOK)
	if !strings.Contains(hist.Corps, fmt.Sprintf("/sessions/%d", session)) || !strings.Contains(hist.Corps, "rtr-wan-01") {
		t.Fatal("session SSH absente de l'historique")
	}
	for _, action := range []string{"console.audit.ssh_opened", "console.audit.ssh_closed", "journal.credential_used", "console.audit.ssh_host_key_trusted"} {
		if compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = ? AND boitier_id = ?`, action, id) == 0 {
			t.Errorf("journal sans %s", action)
		}
	}

	// Autre site, adresse non déclarée : refusés sans rien ouvrir.
	if _, res, err := marc.ouvrirSSH(id, adresseSSHJ7, 0); err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Errorf("technicien d'un autre site : %v %v", res, err)
	}
	if _, res, err := lea.ouvrirSSH(id, "10.1.10.2", 0); err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Errorf("adresse non déclarée : %v %v", res, err)
	}

	// Nouvelle clé d'hôte : refus avant toute authentification.
	ancien := sshd.Load()
	sshd.Store(lancerSSHDJ7(t))
	tm, _, err = lea.ouvrirSSH(id, adresseSSHJ7, coffre)
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, "fin sur clé changée", tm.ferme)
	if _, mdps := sshd.Load().etat(); mdps != 0 {
		t.Fatal("mot de passe envoyé malgré la clé changée")
	}
	ad, _ := connexions.AdresseDeclaree(context.Background(), h.D, id, "ssh:"+adresseSSHJ7)
	if ad.CleHote != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(ancien.cle.PublicKey()))) || ad.CleVue == "" {
		t.Fatalf("clés %+v", ad)
	}
	pageAdmin := exiger(t, "alerte admin", admin.get(fmt.Sprintf("/devices/%d/terminal?c=ssh%%3A%s", id, adresseSSHJ7)), http.StatusOK)
	empreinte := connexions.Empreinte(ad.CleVue)
	if !strings.Contains(strings.ReplaceAll(pageAdmin.Corps, "&#43;", "+"), empreinte) || !strings.Contains(pageAdmin.Corps, "/hostkey") {
		t.Fatal("alerte de clé changée")
	}
	exiger(t, "acceptation par un technicien", lea.post(fmt.Sprintf("/devices/%d/connections/ssh:%s/hostkey", id, adresseSSHJ7),
		url.Values{"empreinte": {empreinte}, "elevation": {lea.elever()}}), http.StatusForbidden)
	exiger(t, "acceptation par l'admin", admin.post(fmt.Sprintf("/devices/%d/connections/ssh:%s/hostkey", id, adresseSSHJ7),
		url.Values{"empreinte": {empreinte}, "elevation": {admin.elever()}}), http.StatusSeeOther)
	tm, _, err = lea.ouvrirSSH(id, adresseSSHJ7, coffre)
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, "invite après acceptation", func() bool { return strings.Contains(tm.Sortie(), "rtr-wan-01#") })
	tm.fermer()
}
