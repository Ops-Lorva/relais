package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/fido"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

var (
	// ErrCleAbsente : aucune clé de sécurité n'est branchée sur le boîtier.
	ErrCleAbsente = errors.New("aucune clé de sécurité branchée")
	// ErrCleRefusee : la clé branchée n'est celle d'aucun technicien du
	// boîtier, ou sa signature ne se vérifie pas.
	ErrCleRefusee = errors.New("clé de sécurité refusée")
	// ErrCleOccupee : une autre demande attend déjà le toucher de la clé.
	ErrCleOccupee = errors.New("clé de sécurité déjà sollicitée")
)

// attenteCle : temps laissé pour toucher la clé.
const attenteCle = 30 * time.Second

// Remplaçables par les tests.
var (
	cheminsCles = fido.Chemins
	ouvrirCle   = fido.Ouvrir
)

// CleBranchee dit si une clé de sécurité est branchée sur le boîtier.
func CleBranchee() bool { return len(cheminsCles()) > 0 }

// uneCle : une seule demande de toucher à la fois.
var uneCle sync.Mutex

// EntrerParCle ouvre le mode technicien au technicien dont la clé de
// sécurité est branchée sur le boîtier : la clé signe au toucher, la
// signature est vérifiée contre la clé publique reçue du hub. L'entrée,
// ou le refus d'une clé qui n'est celle de personne, part dans la file
// d'événements. ErrCleAbsente sans clé, ErrCleRefusee pour une clé
// inconnue, l'erreur de ctx si personne ne la touche.
func EntrerParCle(ctx context.Context, dossier, origine string, maintenant time.Time) (agentproto.ModeTechnicien, error) {
	if !uneCle.TryLock() {
		return agentproto.ModeTechnicien{}, ErrCleOccupee
	}
	defer uneCle.Unlock()
	chemins := cheminsCles()
	if len(chemins) == 0 {
		return agentproto.ModeTechnicien{}, ErrCleAbsente
	}
	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	var cles []fido.Cle
	var qui []agentproto.Technicien
	for _, t := range liste.Liste {
		for _, c := range t.Cles {
			id, err1 := base64.StdEncoding.DecodeString(c.ID)
			publique, err2 := base64.StdEncoding.DecodeString(c.Publique)
			if err1 != nil || err2 != nil || len(id) == 0 {
				continue
			}
			cles, qui = append(cles, fido.Cle{ID: id, Publique: publique}), append(qui, t)
		}
	}
	mt := agentproto.ModeTechnicien{Action: "refus", Origine: origine, Quand: maintenant.Unix(), Moyen: "cle"}
	ctx, annuler := context.WithTimeout(ctx, attenteCle)
	defer annuler()
	refus := error(ErrCleRefusee)
	if liste.RP != "" && len(cles) > 0 {
		for _, chemin := range chemins {
			a, err := ouvrirCle(chemin)
			if err != nil {
				refus = err
				continue
			}
			k, err := fido.Affirmer(ctx, a, liste.RP, cles)
			if err == nil {
				mt.Action, mt.UtilisateurID, mt.Identifiant, mt.Nom = "entree", qui[k].UtilisateurID, qui[k].Identifiant, qui[k].Nom
				break
			}
			if ctx.Err() != nil {
				return agentproto.ModeTechnicien{}, ctx.Err()
			}
			if !errors.Is(err, fido.ErrInconnue) && !errors.Is(err, fido.ErrSignature) {
				// Clé illisible (droits, débranchée en cours de route) :
				// rien à signaler au hub.
				refus = err
			}
		}
	}
	if mt.Action != "entree" && !errors.Is(refus, ErrCleRefusee) {
		return agentproto.ModeTechnicien{}, refus
	}
	s, err := OuvrirSpool(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	m, err := agentproto.Nouveau(agentproto.TTechnicien, mt)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if err := s.Ajouter(m); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if mt.Action != "entree" {
		return agentproto.ModeTechnicien{}, ErrCleRefusee
	}
	return mt, nil
}
