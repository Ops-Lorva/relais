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

// ErrPasPret: the local socket or the web page do not answer.
var ErrPasPret = errors.New("maj : agent pas prêt")

// lienAttendu says whether an update is being applied while the agent was
// connected to the hub: the new version is only healthy once reconnected.
func lienAttendu(dossier string) bool {
	e, ok := lireEtat(dossier)
	return ok && e.Etat == agentproto.MajApplique && e.Lien
}

// sante carries what the agent checks and writes to be healthy, read
// once (the package's settings change in tests).
type sante struct {
	socket, web, chemin, version string
	delai                        time.Duration
}

func santeDe(version string) sante {
	return sante{socket: cheminSocket, web: adresseWeb, chemin: cheminSain, version: version, delai: delaiPret}
}

// ecrireSainQuandPret waits (delaiPret at most) until the local socket and
// the web page accept a connection, then writes cheminSain: running
// version, time. The root helper waits for it after dpkg -i.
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

// ecrireEnFond writes the healthy file without blocking the caller.
func (s sante) ecrireEnFond() {
	go func() {
		if err := s.ecrire(context.Background()); err != nil {
			log.Printf("maj : fichier sain non écrit : %v", err)
		}
	}()
}

// repond says whether adresse accepts a connection.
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
