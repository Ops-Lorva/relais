package maj

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrPasPret : la socket locale ou la page web ne répondent pas.
var ErrPasPret = errors.New("maj : agent pas prêt")

// lienAttendu dit si une mise à jour est en cours d'application alors que
// l'agent était connecté au hub : la nouvelle version n'est saine qu'une
// fois reconnectée.
func lienAttendu(dossier string) bool {
	e, ok := lireEtat(dossier)
	return ok && e.Etat == agentproto.MajApplique && e.Lien
}

// sante porte ce que vérifie et écrit l'agent pour être sain, relu une
// fois (les réglages du paquet changent en test).
type sante struct {
	socket, web, chemin, version string
	delai                        time.Duration
}

func santeDe(version string) sante {
	return sante{socket: cheminSocket, web: adresseWeb, chemin: cheminSain, version: version, delai: delaiPret}
}

// ecrireSainQuandPret attend (delaiPret au plus) que la socket locale et la
// page web acceptent une connexion, puis écrit cheminSain : version qui
// tourne, heure. L'aide root l'attend après dpkg -i.
func ecrireSainQuandPret(ctx context.Context) error { return santeDe(versionCourante).ecrire(ctx) }

func (s sante) ecrire(ctx context.Context) error {
	ctx, fin := context.WithTimeout(ctx, s.delai)
	defer fin()
	for !repond(ctx, "unix", s.socket) || !repond(ctx, "tcp", s.web) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w : socket %s ou page web %s muette", ErrPasPret, s.socket, s.web)
		case <-time.After(100 * time.Millisecond):
		}
	}
	j, err := json.Marshal(sain{Version: s.version, Heure: time.Now().Unix()})
	if err != nil {
		return err
	}
	if err := agentclient.EcrireFichier(s.chemin, append(j, '\n')); err != nil {
		return fmt.Errorf("%s : %w", s.chemin, err)
	}
	return nil
}

// ecrireEnFond écrit le fichier sain sans bloquer l'appelant.
func (s sante) ecrireEnFond() {
	go func() {
		if err := s.ecrire(context.Background()); err != nil {
			log.Printf("maj : fichier sain non écrit : %v", err)
		}
	}()
}

// repond dit si adresse accepte une connexion.
func repond(ctx context.Context, reseau, adresse string) bool {
	var d net.Dialer
	ctx, fin := context.WithTimeout(ctx, time.Second)
	defer fin()
	c, err := d.DialContext(ctx, reseau, adresse)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
