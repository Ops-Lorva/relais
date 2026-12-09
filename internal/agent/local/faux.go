package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Faux est un service du boîtier en mémoire, pour les tests de la page web
// et du menu. Ses champs se règlent avant usage.
type Faux struct {
	EtatBoitier      agentproto.Etat
	EtatHub          EtatHub
	CodeAppairage    string // code accepté par Appairer (normalisé)
	ListeTechniciens []agentproto.Technicien
	PINs             map[string]string // identifiant → PIN
	Cle              string            // identifiant du technicien dont la clé de sécurité est branchée
	ValeursReglages  agentproto.Reglages
	ListeProfils     agentproto.Profils
	EtatProfil       agentproto.ProfilEtat
	EtatWifi         agentproto.EtatWifi
	ListeInterfaces  []string
	ListeVLANs       []int
	LesOutils        outils.Outils
	LesScripts       scripts.Moteur      // nil : moteur vide
	LesOperations    *operations.Service // nil : aucune opération préparée
	// Contenus : dossier → nom → contenu.
	Contenus map[string]map[string][]byte
	// OuvrirConsole ouvre la console d'un port ; nil : refus.
	OuvrirConsole func(port string) (Terminal, error)
	// Connexions : connexions SSH remontées.
	Connexions []agentproto.SSHConnexion

	mu       sync.Mutex
	journaux []string
}

var _ Service = (*Faux)(nil)

func (f *Faux) Etat() agentproto.Etat { f.mu.Lock(); defer f.mu.Unlock(); return f.EtatBoitier }
func (f *Faux) Hub() EtatHub          { f.mu.Lock(); defer f.mu.Unlock(); return f.EtatHub }

func (f *Faux) Appairer(ctx context.Context, url, code string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.EtatHub.Provisionne {
		return errDejaAppaire
	}
	if f.CodeAppairage == "" || agentproto.NormaliserCode(code) != f.CodeAppairage {
		return errors.New("code d'appairage refusé")
	}
	f.EtatHub.Provisionne, f.EtatHub.URL = true, url
	return nil
}

func (f *Faux) Techniciens() []agentproto.Technicien {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := make([]agentproto.Technicien, len(f.ListeTechniciens))
	for i, t := range f.ListeTechniciens {
		l[i] = agentproto.Technicien{UtilisateurID: t.UtilisateurID, Identifiant: t.Identifiant, Nom: t.Nom}
	}
	return l
}

func (f *Faux) CleBranchee() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Cle != ""
}

// EntrerParCle ouvre au technicien dont l'identifiant est Cle.
func (f *Faux) EntrerParCle(_ context.Context, origine string) (Identite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.ListeTechniciens {
		if t.Identifiant == f.Cle {
			return Identite{UtilisateurID: t.UtilisateurID, Identifiant: t.Identifiant, Nom: t.Nom, Origine: origine}, nil
		}
	}
	return Identite{}, ErrRefuse
}

func (f *Faux) EntrerTechnicien(identifiant, pin, origine, _ string) (Identite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.ListeTechniciens {
		if t.Identifiant == identifiant && f.PINs[identifiant] == pin && pin != "" {
			return Identite{UtilisateurID: t.UtilisateurID, Identifiant: t.Identifiant, Nom: t.Nom, Origine: origine}, nil
		}
	}
	return Identite{}, ErrRefuse
}

func (f *Faux) Reglages() agentproto.Reglages {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ValeursReglages
}

func (f *Faux) Profils() (agentproto.Profils, agentproto.ProfilEtat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ListeProfils, f.EtatProfil
}

func (f *Faux) EnregistrerProfil(id Identite, p agentproto.Profil) error {
	f.mu.Lock()
	i := slices.IndexFunc(f.ListeProfils.Liste, func(q agentproto.Profil) bool { return q.Nom == p.Nom })
	if i >= 0 {
		f.ListeProfils.Liste[i] = p
	} else {
		f.ListeProfils.Liste = append(f.ListeProfils.Liste, p)
	}
	f.mu.Unlock()
	f.Journal(id, "profil.enregistrer", p.Nom)
	return nil
}

func (f *Faux) ActiverProfil(id Identite, nom string) error {
	if id.UtilisateurID == 0 && f.LesOperations != nil && f.LesOperations.Occupe() {
		return ErrOperationEnCours
	}
	f.mu.Lock()
	if !slices.ContainsFunc(f.ListeProfils.Liste, func(q agentproto.Profil) bool { return q.Nom == nom }) {
		f.mu.Unlock()
		return errors.New("profil inconnu")
	}
	f.EtatProfil = agentproto.ProfilEtat{Nom: nom, Etat: "essai", Depuis: time.Now().Unix(), Precedent: f.EtatProfil.Nom}
	f.mu.Unlock()
	f.Journal(id, "profil.activer", nom)
	return nil
}

func (f *Faux) ConfirmerProfil(id Identite) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.EtatProfil.Etat != "essai" {
		return errors.New("aucun profil en essai")
	}
	f.EtatProfil.Etat = "actif"
	return nil
}

func (f *Faux) Wifi() agentproto.EtatWifi { f.mu.Lock(); defer f.mu.Unlock(); return f.EtatWifi }

func (f *Faux) ChangerWifiLocal(id Identite, ssid, mdp string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.EtatWifi.Source == "hub" || f.EtatHub.Provisionne {
		return ErrGereParLeHub
	}
	f.EtatWifi.SSID = ssid
	return nil
}

func (f *Faux) Interfaces() []string            { return f.ListeInterfaces }
func (f *Faux) VLANs() []int                    { return f.ListeVLANs }
func (f *Faux) Outils() outils.Outils           { return f.LesOutils }
func (f *Faux) Scripts() scripts.Moteur         { return moteurOuVide(f.LesScripts) }
func (f *Faux) Operations() *operations.Service { return f.LesOperations }

func dossierConnu(d string) bool { return d == "echange" || d == "depots" || d == "captures" }

func (f *Faux) Fichiers(dossier string) ([]Fichier, error) {
	if !dossierConnu(dossier) {
		return nil, errors.New("dossier inconnu")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []Fichier
	for nom, b := range f.Contenus[dossier] {
		l = append(l, Fichier{Dossier: dossier, Nom: nom, Taille: int64(len(b))})
	}
	slices.SortFunc(l, func(a, b Fichier) int { return strings.Compare(a.Nom, b.Nom) })
	return l, nil
}

func (f *Faux) OuvrirFichier(dossier, nom string) (io.ReadCloser, Fichier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.Contenus[dossier][nom]
	if !ok {
		return nil, Fichier{}, errors.New("fichier inconnu")
	}
	return io.NopCloser(bytes.NewReader(b)), Fichier{Dossier: dossier, Nom: nom, Taille: int64(len(b))}, nil
}

func (f *Faux) DeposerFichier(id Identite, nom string, r io.Reader) (Fichier, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return Fichier{}, err
	}
	f.mu.Lock()
	if f.Contenus == nil {
		f.Contenus = map[string]map[string][]byte{}
	}
	if f.Contenus["echange"] == nil {
		f.Contenus["echange"] = map[string][]byte{}
	}
	if _, existe := f.Contenus["echange"][nom]; existe {
		f.mu.Unlock()
		return Fichier{}, ErrExiste
	}
	f.Contenus["echange"][nom] = b
	f.mu.Unlock()
	f.Journal(id, "fichier.depot", nom)
	return Fichier{Dossier: "echange", Nom: nom, Taille: int64(len(b))}, nil
}

func (f *Faux) Console(id Identite, port string, cols, lignes int) (Terminal, error) {
	if f.OuvrirConsole == nil {
		return nil, errors.New("console indisponible")
	}
	return f.OuvrirConsole(port)
}

func (f *Faux) ConnexionSSH(c agentproto.SSHConnexion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Connexions = append(f.Connexions, c)
	return nil
}

func (f *Faux) Journal(id Identite, action, detail string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.journaux = append(f.journaux, id.Identifiant+" "+action+" "+detail)
}

// Journaux rend les actions journalisées : « identifiant action détail ».
func (f *Faux) Journaux() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.journaux)
}
