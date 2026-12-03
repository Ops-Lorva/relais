// Package local est le service du boîtier : seul point d'entrée de la page
// web locale (même processus) et du menu SSH (socket Unix, voir Servir et
// Client). Rien n'y est codé deux fois. Le corps est la tâche 7.
package local

import (
	"context"
	"errors"
	"io"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// CheminSocket est la socket de l'API locale (groupe relais-tech).
const CheminSocket = "/run/relais/agent.sock"

// Erreurs rendues aux appelants.
var (
	// ErrRefuse : identifiant inconnu ou mauvais PIN, indiscernables.
	ErrRefuse = errors.New("identifiant ou PIN refusé")
	// ErrGereParLeHub : le Wi‑Fi se change sur le hub une fois rattaché.
	ErrGereParLeHub = agent.ErrGereParLeHub
	// ErrNonProvisionne : le boîtier n'est pas appairé.
	ErrNonProvisionne = errors.New("boîtier non provisionné")
	// ErrExiste : un fichier de ce nom existe déjà (jamais d'écrasement).
	ErrExiste = errors.New("fichier existant")
)

// Identite est l'appelant : technicien entré par la page web ou le menu.
type Identite struct {
	UtilisateurID int64
	Identifiant   string
	Nom           string
	Origine       string // "web" | "ssh"
}

// EtatHub est le lien du boîtier au hub.
type EtatHub struct {
	Provisionne bool
	EnLigne     bool
	Chemin      string // "tunnel" | "secours" | ""
	Cause       string // etat.tunnel.cause
	Nom         string // nom du boîtier sur le hub
	BoitierID   int64
	URL         string // URL publique du hub
}

// Fichier est un fichier d'un dossier du boîtier.
type Fichier struct {
	Dossier string // "echange" | "depots" | "captures"
	Nom     string
	Taille  int64
	Modifie int64 // secondes Unix
}

// Service est le service du boîtier.
type Service interface {
	Etat() agentproto.Etat
	Hub() EtatHub
	Appairer(ctx context.Context, url, code string) error
	// Techniciens rend les techniciens du site, sans sel ni empreinte.
	Techniciens() []agentproto.Technicien
	// EntrerTechnicien vérifie identifiant et PIN (limites du jalon 2) ;
	// ErrRefuse sinon. L'entrée ou le refus part au hub.
	EntrerTechnicien(identifiant, pin, origine string) (Identite, error)
	// Reglages rend les réglages globaux, en lecture seule.
	Reglages() agentproto.Reglages
	Profils() (agentproto.Profils, agentproto.ProfilEtat)
	EnregistrerProfil(id Identite, p agentproto.Profil) error
	ActiverProfil(id Identite, nom string) error
	ConfirmerProfil(id Identite) error
	Wifi() agentproto.EtatWifi
	// ChangerWifiLocal : ErrGereParLeHub une fois rattaché.
	ChangerWifiLocal(id Identite, ssid, mdp string) error
	// Interfaces et VLANs : listes pour choisir plutôt qu'écrire.
	Interfaces() []string
	VLANs() []int
	Outils() outils.Outils
	// Fichiers liste un dossier : "echange", "depots" ou "captures".
	Fichiers(dossier string) ([]Fichier, error)
	OuvrirFichier(dossier, nom string) (io.ReadCloser, Fichier, error)
	// DeposerFichier écrit dans echange/, jamais par-dessus un fichier
	// existant (ErrExiste).
	DeposerFichier(id Identite, nom string, r io.Reader) (Fichier, error)
	// Console entre dans la salle du port, partagée avec le hub.
	Console(id Identite, port string, cols, lignes int) (Terminal, error)
	// ConnexionSSH remonte une connexion SSH au boîtier (ssh.connexion,
	// file hors ligne) ; appelée par le menu.
	ConnexionSSH(c agentproto.SSHConnexion) error
	// Journal remonte une action au hub par la file du jalon 2.
	Journal(id Identite, action, detail string)
}

// Terminal est une console ouverte : un seul détenteur du clavier, pris et
// rendu.
type Terminal interface {
	io.ReadWriteCloser
	Taille(cols, lignes int) error
	PrendreLaMain() error
	RendreLaMain() error
	Clavier() bool
	Break() error
}

var _ Terminal = (*agent.Place)(nil)

// Composants sont les briques du boîtier assemblées par relais-agent.
type Composants struct {
	Dossier     string
	Etat        func() agentproto.Etat
	Hub         func() EtatHub
	Appairer    func(ctx context.Context, url, code string) error
	Reglages    func() agentproto.Reglages
	Profils     *agent.Profils
	Wifi        *agent.Wifi
	Outils      outils.Outils
	Fournisseur func() *agent.Fournisseur // celui du moment (avant ou après appairage)
	// Envoyer remonte un message au hub, ou le garde en file hors ligne.
	Envoyer func(agentproto.Message) error
}

// Nouveau assemble le service du boîtier.
func Nouveau(c Composants) Service { return &service{c: c} }

type service struct{ c Composants }

var _ Service = (*service)(nil)

func (s *service) Etat() agentproto.Etat                                { return s.c.Etat() }
func (s *service) Hub() EtatHub                                         { return s.c.Hub() }
func (s *service) Appairer(ctx context.Context, url, code string) error { return errors.ErrUnsupported }
func (s *service) Techniciens() []agentproto.Technicien                 { return nil }
func (s *service) EntrerTechnicien(identifiant, pin, origine string) (Identite, error) {
	return Identite{}, errors.ErrUnsupported
}
func (s *service) Reglages() agentproto.Reglages { return s.c.Reglages() }
func (s *service) Profils() (agentproto.Profils, agentproto.ProfilEtat) {
	return agentproto.Profils{}, agentproto.ProfilEtat{}
}
func (s *service) EnregistrerProfil(Identite, agentproto.Profil) error { return errors.ErrUnsupported }
func (s *service) ActiverProfil(Identite, string) error                { return errors.ErrUnsupported }
func (s *service) ConfirmerProfil(Identite) error                      { return errors.ErrUnsupported }
func (s *service) Wifi() agentproto.EtatWifi                           { return agentproto.EtatWifi{} }
func (s *service) ChangerWifiLocal(Identite, string, string) error     { return errors.ErrUnsupported }
func (s *service) Interfaces() []string                                { return nil }
func (s *service) VLANs() []int                                        { return nil }
func (s *service) Outils() outils.Outils                               { return s.c.Outils }
func (s *service) Fichiers(string) ([]Fichier, error)                  { return nil, errors.ErrUnsupported }
func (s *service) OuvrirFichier(string, string) (io.ReadCloser, Fichier, error) {
	return nil, Fichier{}, errors.ErrUnsupported
}
func (s *service) DeposerFichier(Identite, string, io.Reader) (Fichier, error) {
	return Fichier{}, errors.ErrUnsupported
}
func (s *service) Console(Identite, string, int, int) (Terminal, error) {
	return nil, errors.ErrUnsupported
}
func (s *service) ConnexionSSH(agentproto.SSHConnexion) error { return errors.ErrUnsupported }
func (s *service) Journal(Identite, string, string)           {}
