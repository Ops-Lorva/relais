package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/ecran"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// delaiSocketWeb borne la connexion au socket de relais-web et l'attente
// de l'écran : le hub attend flux.ouvert dix secondes.
const delaiSocketWeb = 9 * time.Second

// Raisons de refus d'un flux web.
var (
	ErrWebIndisponible = errors.New("écran web indisponible")
	ErrWebOccupe       = errors.New("écran web occupé")
)

// ouvrirWeb ouvre l'écran d'un navigateur sur la page d'un équipement, par
// le socket de relais-web.socket (cfg.SocketWeb) : serveur X et navigateur
// tournent sous le compte relais-web, qui ne lit pas l'état de l'agent.
// Un écran à la fois. L'adresse suit la règle du flux tcp : littérale,
// privée, hors adresses du boîtier et réseaux de ses tunnels ; les mêmes
// réseaux sont interdits au navigateur pour toute la session.
func (f *Fournisseur) ouvrirWeb(o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if f.cfg.SocketWeb == "" {
		return nil, ErrTypeNonServi
	}
	cible, ok := agentproto.CibleWeb(o.Cible)
	if !ok || cible != o.Cible {
		return nil, ErrCibleRefusee
	}
	u, err := url.Parse(cible)
	if err != nil {
		return nil, ErrCibleRefusee
	}
	if a, err := netip.ParseAddr(u.Hostname()); err != nil || f.cibleDuBoitier(a) {
		return nil, ErrCibleRefusee
	}
	f.mu.Lock()
	if f.web {
		f.mu.Unlock()
		return nil, ErrWebOccupe
	}
	f.web = true
	f.mu.Unlock()

	largeur, hauteur := agentproto.TailleWeb(o.Cols, o.Lignes)
	d := ecran.Demande{URL: cible, Largeur: largeur, Hauteur: hauteur, Interdits: f.reseauxInterditsWeb()}
	conn, lecteur, err := demanderEcran(f.cfg.SocketWeb, d)
	if err != nil {
		f.libererWeb()
		log.Printf("web : %s : %v", f.cfg.SocketWeb, err)
		var refus refusEcran
		if errors.As(err, &refus) {
			return nil, refus
		}
		return nil, ErrWebIndisponible
	}
	return &fluxWeb{conn: conn, lecteur: lecteur, liberer: f.libererWeb}, nil
}

// refusEcran est une raison rendue par le service, donnée telle quelle.
type refusEcran string

func (r refusEcran) Error() string { return string(r) }

func demanderEcran(socket string, d ecran.Demande) (net.Conn, *bufio.Reader, error) {
	conn, err := net.DialTimeout("unix", socket, delaiSocketShell)
	if err != nil {
		return nil, nil, err
	}
	b, _ := json.Marshal(d)
	conn.SetDeadline(time.Now().Add(delaiSocketWeb))
	lecteur := bufio.NewReader(conn)
	var r ecran.Reponse
	if _, err = conn.Write(append(b, '\n')); err == nil {
		var ligne []byte
		if ligne, err = lecteur.ReadBytes('\n'); err == nil {
			err = json.Unmarshal(ligne, &r)
		}
	}
	conn.SetDeadline(time.Time{})
	if err == nil && r.Erreur != "" {
		err = refusEcran(r.Erreur)
	}
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, lecteur, nil
}

// reseauxInterditsWeb rend les réseaux fermés au navigateur : adresses du
// boîtier, réseaux de ses tunnels, réseau du tunnel vers le hub.
func (f *Fournisseur) reseauxInterditsWeb() []string {
	var r []string
	agentclient.VerrouEtat.Lock()
	if f.etat.Tunnel != nil {
		if p, err := netip.ParsePrefix(f.etat.Tunnel.Reseau); err == nil {
			r = append(r, p.Masked().String())
		}
	}
	agentclient.VerrouEtat.Unlock()
	for _, p := range f.reseauxBoitier() {
		r = append(r, p.String())
	}
	return r
}

func (f *Fournisseur) libererWeb() {
	f.mu.Lock()
	f.web = false
	f.mu.Unlock()
}

// fluxWeb porte le flux RFB de l'écran ; sa fermeture ferme le socket, et
// le service tue alors le navigateur et le serveur X.
type fluxWeb struct {
	conn    net.Conn
	lecteur *bufio.Reader
	liberer func()
	une     sync.Once
}

// Read rend io.EOF à la fin de l'écran (« fin du flux »).
func (fw *fluxWeb) Read(b []byte) (int, error) {
	n, err := fw.lecteur.Read(b)
	if err != nil && errors.Is(err, net.ErrClosed) {
		err = io.EOF
	}
	return n, err
}

func (fw *fluxWeb) Write(b []byte) (int, error) { return fw.conn.Write(b) }

// Taille et Break sont sans effet sur un écran.
func (fw *fluxWeb) Taille(cols, lignes int) error { return nil }
func (fw *fluxWeb) Break() error                  { return nil }

func (fw *fluxWeb) Close() error {
	fw.une.Do(func() {
		fw.conn.Close()
		fw.liberer()
	})
	return nil
}
