// Package local is the box service: the only entry point of the local web
// page (same process) and of the SSH menu (Unix socket, see Servir and
// Client). Nothing in it is coded twice. The body is task 7.
package local

import (
	"context"
	"errors"
	"io"
	"log"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// CheminSocket is the socket of the local API (relais-tech group).
const CheminSocket = "/run/relais/agent.sock"

// Errors returned to callers.
var (
	// ErrRefuse: unknown identifier or wrong PIN, indistinguishable.
	ErrRefuse = errors.New("identifiant ou PIN refusé")
	// ErrGereParLeHub: the Wi‑Fi is changed on the hub once attached.
	ErrGereParLeHub = agent.ErrGereParLeHub
	// ErrNonProvisionne: the box is not paired.
	ErrNonProvisionne = errors.New("boîtier non provisionné")
	// ErrExiste: a file with this name already exists (never overwritten).
	ErrExiste = errors.New("fichier existant")
	// ErrOperationEnCours: a prepared operation is started, the client
	// starts nothing else.
	ErrOperationEnCours = errors.New("opération préparée en cours")
)

// Identite is the caller: technician come in through the web page or the
// menu.
type Identite struct {
	UtilisateurID int64
	Identifiant   string
	Nom           string
	Origine       string // "web" | "ssh"
}

// EtatHub is the box's link to the hub.
type EtatHub struct {
	Provisionne bool
	EnLigne     bool
	Chemin      string // "tunnel" | "secours" | ""
	Cause       string // etat.tunnel.cause
	Nom         string // box name on the hub
	BoitierID   int64
	URL         string // public URL of the hub
}

// Fichier is a file of a folder of the box.
type Fichier struct {
	Dossier string // "echange" | "depots" | "captures"
	Nom     string
	Taille  int64
	Modifie int64 // Unix seconds
}

// Service is the box service.
type Service interface {
	Etat() agentproto.Etat
	Hub() EtatHub
	Appairer(ctx context.Context, url, code string) error
	// Techniciens returns the site's technicians, without salt or hash.
	Techniciens() []agentproto.Technicien
	// EntrerTechnicien checks identifier and PIN (attempt limits per
	// identifier and source address, per address, global ceiling);
	// ErrRefuse otherwise. source: address of the workstation (web page),
	// empty otherwise. The entry or the refusal goes to the hub.
	EntrerTechnicien(identifiant, pin, origine, source string) (Identite, error)
	// CleBranchee says whether a security key is plugged into the box.
	CleBranchee() bool
	// EntrerParCle opens technician mode to the one whose security key is
	// plugged in, once the key is touched; ErrRefuse for a key that belongs
	// to nobody. The entry or the refusal goes to the hub.
	EntrerParCle(ctx context.Context, origine string) (Identite, error)
	// Reglages returns the global settings, read-only.
	Reglages() agentproto.Reglages
	Profils() (agentproto.Profils, agentproto.ProfilEtat)
	EnregistrerProfil(id Identite, p agentproto.Profil) error
	ActiverProfil(id Identite, nom string) error
	ConfirmerProfil(id Identite) error
	Wifi() agentproto.EtatWifi
	// ChangerWifiLocal: ErrGereParLeHub once attached.
	ChangerWifiLocal(id Identite, ssid, mdp string) error
	// Interfaces and VLANs: lists to choose from rather than type.
	Interfaces() []string
	VLANs() []int
	Outils() outils.Outils
	// Scripts returns the scripts engine; never nil (empty engine without
	// an engine). Client-mode filtering is done through Lister(false) and
	// Demande.Technicien; a prepared operation in progress refuses the
	// client's starts (ErrOperationEnCours).
	Scripts() scripts.Moteur
	// Operations returns the prepared operations (client mode, web page);
	// nil without them.
	Operations() *operations.Service
	// Fichiers lists a folder: "echange", "depots" or "captures".
	Fichiers(dossier string) ([]Fichier, error)
	OuvrirFichier(dossier, nom string) (io.ReadCloser, Fichier, error)
	// DeposerFichier writes into echange/, never over an existing file
	// (ErrExiste).
	DeposerFichier(id Identite, nom string, r io.Reader) (Fichier, error)
	// Console enters the port's room, shared with the hub.
	Console(id Identite, port string, cols, lignes int) (Terminal, error)
	// ConnexionSSH reports an SSH connection to the box (ssh.connexion,
	// offline queue); called by the menu.
	ConnexionSSH(c agentproto.SSHConnexion) error
	// Journal reports an action to the hub through the milestone 2 queue.
	Journal(id Identite, action, detail string)
}

// Terminal is an open console: a single holder of the keyboard, taken and
// given back.
type Terminal interface {
	io.ReadWriteCloser
	Taille(cols, lignes int) error
	PrendreLaMain() error
	RendreLaMain() error
	Clavier() bool
	Break() error
}

var _ Terminal = (*agent.Place)(nil)

// DossierEchange is the technicians' exchange folder (2770
// relais:relais-tech), outside the state folder.
const DossierEchange = "/srv/relais/echange"

// Composants are the box's building blocks assembled by relais-agent.
type Composants struct {
	Dossier string
	// Echange is the exchange folder; empty: DossierEchange.
	Echange     string
	Etat        func() agentproto.Etat
	Hub         func() EtatHub
	Appairer    func(ctx context.Context, url, code string) error
	Reglages    func() agentproto.Reglages
	Profils     *agent.Profils
	Wifi        *agent.Wifi
	Outils      outils.Outils
	Scripts     scripts.Moteur            // nil: no script
	Fournisseur func() *agent.Fournisseur // the current one (before or after pairing)
	// Envoyer reports a message to the hub, or keeps it in the offline queue.
	Envoyer func(agentproto.Message) error
	// Operations: operations prepared by the hub; nil: none.
	Operations *operations.Service
}

// errDejaAppaire: a paired box is not re-paired on top; it must first be
// revoked on the hub.
var errDejaAppaire = errors.New("boîtier déjà appairé")

// Nouveau assembles the box service.
func Nouveau(c Composants) Service {
	if c.Echange == "" {
		c.Echange = DossierEchange
	}
	return &service{c: c}
}

type service struct{ c Composants }

var _ Service = (*service)(nil)

func (s *service) Etat() agentproto.Etat {
	if s.c.Etat == nil {
		return agentproto.Etat{}
	}
	return s.c.Etat()
}

func (s *service) Hub() EtatHub {
	if s.c.Hub == nil {
		return EtatHub{}
	}
	return s.c.Hub()
}

// Appairer follows the path of relais-agent appairer; servir sees
// agent.json and connects.
func (s *service) Appairer(ctx context.Context, url, code string) error {
	if s.Hub().Provisionne {
		return errDejaAppaire
	}
	if s.c.Appairer == nil {
		return errors.ErrUnsupported
	}
	if err := s.c.Appairer(ctx, url, code); err != nil {
		return err
	}
	s.Journal(Identite{}, "appairage", url)
	return nil
}

// Techniciens rereads techniciens.json: renamed on revocation, the list
// is empty.
func (s *service) Techniciens() []agentproto.Technicien {
	tt, err := agent.ChargerTechniciens(s.c.Dossier)
	if err != nil {
		log.Printf("techniciens : %v", err)
		return nil
	}
	var l []agentproto.Technicien
	for _, t := range tt.Liste() {
		l = append(l, agentproto.Technicien{UtilisateurID: t.UtilisateurID, Identifiant: t.Identifiant, Nom: t.Nom})
	}
	return l
}

// EntrerTechnicien goes through agent.EntrerTechnicien (attempt limits,
// entry or refusal queued for the hub). Blocked, agent.ErrTropDEssais.
func (s *service) EntrerTechnicien(identifiant, pin, origine, source string) (Identite, error) {
	mt, err := agent.EntrerTechnicien(s.c.Dossier, identifiant, pin, origine, source, time.Now())
	if err != nil {
		return Identite{}, err
	}
	if mt.Action != "entree" {
		return Identite{}, ErrRefuse
	}
	return Identite{UtilisateurID: mt.UtilisateurID, Identifiant: mt.Identifiant, Nom: mt.Nom, Origine: origine}, nil
}

func (s *service) CleBranchee() bool { return agent.CleBranchee() }

func (s *service) EntrerParCle(ctx context.Context, origine string) (Identite, error) {
	mt, err := agent.EntrerParCle(ctx, s.c.Dossier, origine, time.Now())
	if errors.Is(err, agent.ErrCleRefusee) {
		return Identite{}, ErrRefuse
	}
	if err != nil {
		return Identite{}, err
	}
	return Identite{UtilisateurID: mt.UtilisateurID, Identifiant: mt.Identifiant, Nom: mt.Nom, Origine: origine}, nil
}

func (s *service) Reglages() agentproto.Reglages {
	if s.c.Reglages == nil {
		return agentproto.Reglages{}
	}
	return s.c.Reglages()
}

func (s *service) Profils() (agentproto.Profils, agentproto.ProfilEtat) {
	if s.c.Profils == nil {
		return agentproto.Profils{}, agentproto.ProfilEtat{}
	}
	return s.c.Profils.Liste()
}

func (s *service) EnregistrerProfil(id Identite, p agentproto.Profil) error {
	if s.c.Profils == nil {
		return errors.ErrUnsupported
	}
	if err := s.c.Profils.Enregistrer(p); err != nil {
		return err
	}
	s.Journal(id, "profil.enregistrer", p.Nom)
	return nil
}

// ActiverProfil applies nom right away, without trial or rollback: from
// the local page, one is standing in front of the box.
func (s *service) ActiverProfil(id Identite, nom string) error {
	if id.UtilisateurID == 0 && s.c.Operations != nil && s.c.Operations.Occupe() {
		return ErrOperationEnCours
	}
	if s.c.Profils == nil {
		return errors.ErrUnsupported
	}
	if err := s.c.Profils.Activer(nom, agent.ConfirmationDirecte); err != nil {
		return err
	}
	s.Journal(id, "profil.activer", nom)
	return nil
}

func (s *service) ConfirmerProfil(id Identite) error {
	if s.c.Profils == nil {
		return errors.ErrUnsupported
	}
	if err := s.c.Profils.Confirmer(); err != nil {
		return err
	}
	s.Journal(id, "profil.confirmer", "")
	return nil
}

func (s *service) Wifi() agentproto.EtatWifi {
	if s.c.Wifi == nil {
		return agentproto.EtatWifi{}
	}
	if e := s.c.Wifi.Etat(); e != nil {
		return *e
	}
	return agentproto.EtatWifi{}
}

// ChangerWifiLocal: attached to the hub, the Wi‑Fi is the hub's
// (ErrGereParLeHub), even if agent.Wifi has not applied it yet.
func (s *service) ChangerWifiLocal(id Identite, ssid, mdp string) error {
	if s.Hub().Provisionne || s.Wifi().Source == "hub" {
		return ErrGereParLeHub
	}
	if s.c.Wifi == nil {
		return errors.ErrUnsupported
	}
	if err := s.c.Wifi.ChangerLocal(ssid, mdp); err != nil {
		return err
	}
	s.Journal(id, "wifi.changer", ssid)
	return nil
}

func (s *service) Interfaces() []string {
	if s.c.Profils == nil {
		return nil
	}
	return s.c.Profils.Interfaces()
}

func (s *service) VLANs() []int {
	if s.c.Profils == nil {
		return nil
	}
	return s.c.Profils.VLANs()
}

func (s *service) Outils() outils.Outils           { return s.c.Outils }
func (s *service) Operations() *operations.Service { return s.c.Operations }

func (s *service) Scripts() scripts.Moteur {
	if s.c.Operations == nil {
		return moteurOuVide(s.c.Scripts)
	}
	return moteurPendantOperation{moteurOuVide(s.c.Scripts), s.c.Operations}
}

// moteurPendantOperation refuses the client's starts during a prepared
// operation: a single client action at a time.
type moteurPendantOperation struct {
	scripts.Moteur
	ops *operations.Service
}

func (m moteurPendantOperation) Lancer(ctx context.Context, d scripts.Demande) (string, error) {
	if !d.Technicien && m.ops.Occupe() {
		return "", ErrOperationEnCours
	}
	return m.Moteur.Lancer(ctx, d)
}

// Console lets id into the port's room, shared with the hub.
func (s *service) Console(id Identite, port string, cols, lignes int) (Terminal, error) {
	if s.c.Fournisseur == nil || s.c.Fournisseur() == nil {
		return nil, errors.ErrUnsupported
	}
	p, err := s.c.Fournisseur().ConsoleLocale(port, id.UtilisateurID, id.Identifiant, cols, lignes)
	if err != nil {
		return nil, err
	}
	s.Journal(id, "console", port)
	return p, nil
}

// ConnexionSSH reports c to the hub, or keeps it queued.
func (s *service) ConnexionSSH(c agentproto.SSHConnexion) error {
	if s.c.Envoyer == nil {
		return errors.ErrUnsupported
	}
	m, err := agentproto.Nouveau(agentproto.TSSHConnexion, c)
	if err != nil {
		return err
	}
	return s.c.Envoyer(m)
}

// Journal records the action in the agent's log: the protocol has no
// message for local actions yet.
func (s *service) Journal(id Identite, action, detail string) {
	qui := id.Identifiant
	if qui == "" {
		qui = "boîtier"
	}
	log.Printf("local : %s (%s) %s %s", qui, id.Origine, action, detail)
}
