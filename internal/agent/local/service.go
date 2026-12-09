// Package local est le service du boîtier : seul point d'entrée de la page
// web locale (même processus) et du menu SSH (socket Unix, voir Servir et
// Client). Rien n'y est codé deux fois. Le corps est la tâche 7.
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
	// ErrOperationEnCours : une opération préparée est démarrée, le client
	// ne lance rien d'autre.
	ErrOperationEnCours = errors.New("opération préparée en cours")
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
	// EntrerTechnicien vérifie identifiant et PIN (limites d'essais par
	// identifiant et adresse source, par adresse, plafond global) ;
	// ErrRefuse sinon. source : adresse du poste (page web), vide sinon.
	// L'entrée ou le refus part au hub.
	EntrerTechnicien(identifiant, pin, origine, source string) (Identite, error)
	// CleBranchee dit si une clé de sécurité est branchée sur le boîtier.
	CleBranchee() bool
	// EntrerParCle ouvre le mode technicien à celui dont la clé de
	// sécurité est branchée, une fois la clé touchée ; ErrRefuse pour une
	// clé qui n'est celle de personne. L'entrée ou le refus part au hub.
	EntrerParCle(ctx context.Context, origine string) (Identite, error)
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
	// Scripts rend le moteur de scripts ; jamais nil (moteur vide sans
	// moteur). Le filtrage du mode client se fait par Lister(false) et
	// Demande.Technicien ; une opération préparée en cours refuse les
	// lancements du client (ErrOperationEnCours).
	Scripts() scripts.Moteur
	// Operations rend les opérations préparées (mode client, page web) ;
	// nil sans elles.
	Operations() *operations.Service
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

// DossierEchange est le dossier d'échange des techniciens (2770
// relais:relais-tech), hors du dossier d'état.
const DossierEchange = "/srv/relais/echange"

// Composants sont les briques du boîtier assemblées par relais-agent.
type Composants struct {
	Dossier string
	// Echange est le dossier d'échange ; vide : DossierEchange.
	Echange     string
	Etat        func() agentproto.Etat
	Hub         func() EtatHub
	Appairer    func(ctx context.Context, url, code string) error
	Reglages    func() agentproto.Reglages
	Profils     *agent.Profils
	Wifi        *agent.Wifi
	Outils      outils.Outils
	Scripts     scripts.Moteur            // nil : aucun script
	Fournisseur func() *agent.Fournisseur // celui du moment (avant ou après appairage)
	// Envoyer remonte un message au hub, ou le garde en file hors ligne.
	Envoyer func(agentproto.Message) error
	// Operations : opérations préparées par le hub ; nil : aucune.
	Operations *operations.Service
}

// errDejaAppaire : un boîtier appairé ne se réappaire pas par-dessus ; il
// faut d'abord le révoquer sur le hub.
var errDejaAppaire = errors.New("boîtier déjà appairé")

// Nouveau assemble le service du boîtier.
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

// Appairer suit le chemin de relais-agent appairer ; servir voit agent.json
// et se connecte.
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

// Techniciens relit techniciens.json : renommée à la révocation, la liste
// est vide.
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

// EntrerTechnicien passe par agent.EntrerTechnicien (limites d'essais,
// entrée ou refus en file pour le hub). Bloqué, agent.ErrTropDEssais.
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

// ActiverProfil applique nom tout de suite, sans essai ni retour : depuis
// la page locale, on est devant le boîtier.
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

// ChangerWifiLocal : rattaché au hub, le Wi‑Fi est le sien (ErrGereParLeHub),
// même si agent.Wifi ne l'a pas encore appliqué.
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

// moteurPendantOperation refuse les lancements du client pendant une
// opération préparée : une seule action du client à la fois.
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

// Console fait entrer id dans la salle du port, partagée avec le hub.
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

// ConnexionSSH remonte c au hub, ou la garde en file.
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

// Journal note l'action dans le journal de l'agent : le protocole n'a pas
// encore de message pour les actions locales.
func (s *service) Journal(id Identite, action, detail string) {
	qui := id.Identifiant
	if qui == "" {
		qui = "boîtier"
	}
	log.Printf("local : %s (%s) %s %s", qui, id.Origine, action, detail)
}
