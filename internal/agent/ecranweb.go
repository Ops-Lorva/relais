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

// delaiSocketWeb bounds the connection to the relais-web socket and the
// wait for the screen: the hub waits ten seconds for flux.ouvert.
const delaiSocketWeb = 9 * time.Second

// Reasons for refusing a web stream.
var (
	ErrWebIndisponible = errors.New("écran web indisponible")
	ErrWebOccupe       = errors.New("écran web occupé")
)

// ouvrirWeb opens a browser screen on a device's page, through the
// relais-web.socket socket (cfg.SocketWeb): the X server and the browser
// run under the relais-web account, which does not read the agent's
// state. One screen at a time. The address follows the tcp stream rule:
// literal (private or public), outside the box's addresses and its
// tunnels' networks; the same networks are forbidden to the browser for
// the whole session.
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

// refusEcran is a reason returned by the service, passed on as is.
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

// reseauxInterditsWeb returns the networks closed to the browser: the
// box's addresses, its tunnels' networks, the network of the tunnel to
// the hub.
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

// fluxWeb carries the screen's RFB stream; closing it closes the socket,
// and the service then kills the browser and the X server.
type fluxWeb struct {
	conn    net.Conn
	lecteur *bufio.Reader
	liberer func()
	une     sync.Once
}

// Read returns io.EOF at the end of the screen ("fin du flux").
func (fw *fluxWeb) Read(b []byte) (int, error) {
	n, err := fw.lecteur.Read(b)
	if err != nil && errors.Is(err, net.ErrClosed) {
		err = io.EOF
	}
	return n, err
}

func (fw *fluxWeb) Write(b []byte) (int, error) { return fw.conn.Write(b) }

// Taille and Break have no effect on a screen.
func (fw *fluxWeb) Taille(cols, lignes int) error { return nil }
func (fw *fluxWeb) Break() error                  { return nil }

func (fw *fluxWeb) Close() error {
	fw.une.Do(func() {
		fw.conn.Close()
		fw.liberer()
	})
	return nil
}
