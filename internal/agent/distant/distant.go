// Package distant drives the box's tools from the hub: outil.lancer and
// outil.arreter arrive through the agent link, the output goes back as
// outil.ligne then outil.fin; a capture is dropped at the hub through
// POST /agent/v1/captures. Same validations and limits as the tools
// started on the box.
package distant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Limits of the messages to the hub (512 KiB per message, JSON escaping
// included).
const (
	// periodeLignes: 50 outil.ligne per second at most; the lines that
	// arrive in between are grouped.
	periodeLignes = time.Second / 50
	// octetsMessage bounds the lines of an outil.ligne and of an outil.fin.
	octetsMessage = 64 << 10
	// lignesFin: lines kept in outil.fin.
	lignesFin = 200
	// delaiDepot: after this delay, a capture drop is abandoned (the hub
	// closes the execution 20 min after the planned end of the capture).
	delaiDepot = 20 * time.Minute
	// delaiFin: after this delay offline, outil.fin is abandoned.
	delaiFin = 30 * time.Minute
	// suffixeEnvoye marks a dropped capture: nothing is ever deleted, and
	// outils no longer lists the file.
	suffixeEnvoye = ".envoye"
)

// Brancher adds to c.Gestionnaires (already set, before c.Executer) the
// handling of outil.* messages by o. client drops the captures (nil:
// default client) on the /agent/v1 base returned by url at each drop,
// with token c.Jeton; the captures are read from the state folder of
// c.CheminEtat. Everything goes through c's current connection, tunnel
// or fallback.
func Brancher(c *agentclient.Client, o outils.Outils, client *http.Client, url func() string) {
	dossier := ""
	if c.CheminEtat != "" {
		dossier = filepath.Dir(c.CheminEtat)
	}
	d := nouveau(o, c.Envoyer, c.Jeton, client, url, dossier, c.SignalerRevocation)
	if c.Gestionnaires == nil {
		c.Gestionnaires = map[string]func(agentproto.Message) error{}
	}
	c.Gestionnaires[agentproto.TOutilLancer] = d.lancer
	c.Gestionnaires[agentproto.TOutilArreter] = d.arreter
}

// distant relays the tools started by the hub.
type distant struct {
	o       outils.Outils
	envoyer func(agentproto.Message) error
	jeton   string
	http    *http.Client
	url     func() string
	dossier string // agent state: captures under outils.DossierCaptures
	revoque func()

	// Replaced in tests.
	periodeLignes      time.Duration
	repliMin, repliMax time.Duration

	mu      sync.Mutex
	enCours map[string]*execution // by hub ID
}

// execution is a tool started by the hub: its local ID once started, and
// a stop requested before.
type execution struct {
	local string
	arret bool
}

func nouveau(o outils.Outils, envoyer func(agentproto.Message) error, jeton string, client *http.Client, url func() string, dossier string, revoque func()) *distant {
	if client == nil {
		client = &http.Client{}
	}
	if revoque == nil {
		revoque = func() {}
	}
	return &distant{
		o: o, envoyer: envoyer, jeton: jeton, http: client, url: url, dossier: dossier, revoque: revoque,
		periodeLignes: periodeLignes, repliMin: time.Second, repliMax: 30 * time.Second,
		enCours: map[string]*execution{},
	}
}

// lancer handles outil.lancer. The agent link waits for the handlers to
// return: everything is done in the background. An ID already running is
// ignored.
func (d *distant) lancer(m agentproto.Message) error {
	var l agentproto.OutilLancer
	if err := m.Lire(&l); err != nil {
		return err
	}
	if l.ID == "" {
		return errors.New("outil.lancer sans id")
	}
	d.mu.Lock()
	if d.enCours[l.ID] != nil {
		d.mu.Unlock()
		return nil
	}
	d.enCours[l.ID] = &execution{}
	d.mu.Unlock()
	go d.executer(l)
	return nil
}

// arreter handles outil.arreter; an unknown or finished ID is ignored.
func (d *distant) arreter(m agentproto.Message) error {
	var a agentproto.OutilArreter
	if err := m.Lire(&a); err != nil {
		return err
	}
	d.mu.Lock()
	e := d.enCours[a.ID]
	local := ""
	if e != nil {
		e.arret = true
		local = e.local
	}
	d.mu.Unlock()
	if local != "" {
		return d.o.Arreter(local)
	}
	return nil
}

// executer starts l, relays its output, drops the capture, then sends
// outil.fin.
func (d *distant) executer(l agentproto.OutilLancer) {
	defer func() {
		d.mu.Lock()
		delete(d.enCours, l.ID)
		d.mu.Unlock()
	}()
	ctx := context.Background()
	if l.Type == agentproto.OutilDNS {
		r, err := d.o.Resoudre(ctx, l.Params["nom"], l.Params["serveur"])
		if err != nil {
			d.finir(agentproto.OutilFin{ID: l.ID, Erreur: err.Error()})
			return
		}
		d.relayer(l.ID, lignesDe(r.Lignes))
		d.finir(agentproto.OutilFin{ID: l.ID, Resultat: resultat(r)})
		return
	}
	local, err := d.demarrer(ctx, l)
	if err != nil {
		d.finir(agentproto.OutilFin{ID: l.ID, Erreur: err.Error()})
		return
	}
	d.mu.Lock()
	e := d.enCours[l.ID]
	e.local = local
	arret := e.arret
	d.mu.Unlock()
	if arret {
		d.o.Arreter(local)
	}
	lignes, fin, err := d.o.Suivre(local)
	if err != nil {
		d.finir(agentproto.OutilFin{ID: l.ID, Erreur: err.Error()})
		return
	}
	d.relayer(l.ID, lignes)
	r := fin()
	f := agentproto.OutilFin{ID: l.ID, Resultat: resultat(r)}
	if l.Type == agentproto.OutilCapture && r.Fichier != "" {
		f.Capture = d.deposer(l.ID, filepath.Join(d.dossier, outils.DossierCaptures, filepath.Base(r.Fichier)))
	}
	d.finir(f)
}

// demarrer validates the hub's parameters and starts the tool; the rules
// are those of outils, only the conversions are done here.
func (d *distant) demarrer(ctx context.Context, l agentproto.OutilLancer) (string, error) {
	p := l.Params
	// Never an option slipped in as an argument, whatever outils says.
	for _, k := range []string{"cible", "interface", "profil"} {
		if strings.HasPrefix(p[k], "-") {
			return "", fmt.Errorf("%w : %s %q", outils.ErrInvalide, k, p[k])
		}
	}
	switch l.Type {
	case agentproto.OutilPing:
		n := 0
		if s := p["nombre"]; s != "" {
			var err error
			if n, err = strconv.Atoi(s); err != nil {
				return "", fmt.Errorf("%w : nombre %q", outils.ErrInvalide, s)
			}
		}
		return d.o.Ping(ctx, p["cible"], n)
	case agentproto.OutilTraceroute:
		return d.o.Traceroute(ctx, p["cible"])
	case agentproto.OutilScan:
		return d.o.Scanner(ctx, outils.Scan{Profil: p["profil"], Cible: p["cible"]})
	case agentproto.OutilCapture:
		secondes, err := strconv.ParseInt(p["duree"], 10, 64)
		if err != nil {
			return "", fmt.Errorf("%w : durée %q", outils.ErrInvalide, p["duree"])
		}
		taille, err := strconv.ParseInt(p["taille_max"], 10, 64)
		if err != nil {
			return "", fmt.Errorf("%w : taille %q", outils.ErrInvalide, p["taille_max"])
		}
		return d.o.Capturer(ctx, outils.Capture{Interface: p["interface"], Filtre: p["filtre"],
			Duree: time.Duration(secondes) * time.Second, TailleMax: taille})
	}
	return "", fmt.Errorf("%w : outil %q", outils.ErrInvalide, l.Type)
}

// relayer sends the lines as outil.ligne until the channel is closed: one
// message per period at most, pending lines grouped (separated by \n).
// Offline, the lines are lost: outil.fin carries the last ones.
func (d *distant) relayer(id string, lignes <-chan string) {
	tic := time.NewTicker(d.periodeLignes)
	defer tic.Stop()
	var attente []string
	envoyer := func() {
		for len(attente) > 0 {
			var groupe []string
			groupe, attente = prendre(attente, octetsMessage)
			if m, err := agentproto.Nouveau(agentproto.TOutilLigne, agentproto.OutilLigne{ID: id, Ligne: strings.Join(groupe, "\n")}); err == nil {
				d.envoyer(m)
			}
			if len(attente) > 0 {
				return // the rest at the next period
			}
		}
	}
	for {
		select {
		case l, ok := <-lignes:
			if !ok {
				for len(attente) > 0 {
					<-tic.C
					envoyer()
				}
				return
			}
			attente = append(attente, l)
		case <-tic.C:
			envoyer()
		}
	}
}

// prendre returns the first lines of l (at least one, truncated if
// needed) as long as they fit in octets, and the rest.
func prendre(l []string, octets int) ([]string, []string) {
	n, total := 0, 0
	for n < len(l) && (n == 0 || total+len(l[n])+1 <= octets) {
		total += len(l[n]) + 1
		n++
	}
	groupe := l[:n:n]
	if len(groupe[0]) > octets {
		groupe = []string{groupe[0][:octets]}
	}
	return groupe, l[n:]
}

// lignesDe returns a closed channel carrying l.
func lignesDe(l []string) <-chan string {
	c := make(chan string, len(l))
	for _, x := range l {
		c <- x
	}
	close(c)
	return c
}

// resultat converts outils' result for outil.fin: the last lines only,
// within the limit of a message.
func resultat(r outils.Resultat) *agentproto.ResultatOutil {
	ro := &agentproto.ResultatOutil{Type: r.Type, Debut: r.Debut, Fin: r.Fin, Erreur: r.Erreur}
	lignes := r.Lignes
	if len(lignes) > lignesFin {
		lignes = lignes[len(lignes)-lignesFin:]
	}
	total := 0
	debut := len(lignes)
	for debut > 0 && total+len(lignes[debut-1])+1 <= octetsMessage {
		debut--
		total += len(lignes[debut]) + 1
	}
	ro.Lignes = append([]string(nil), lignes[debut:]...)
	for _, h := range r.Hotes {
		ro.Hotes = append(ro.Hotes, agentproto.HoteScan{IP: h.IP, MAC: h.MAC, Fabricant: h.Fabricant, Nom: h.Nom, Ports: h.Ports, Banniere: h.Banniere, Description: h.Description, Genre: h.Genre})
	}
	return ro
}

// finir sends outil.fin, waiting for the link to the hub if it is cut.
func (d *distant) finir(f agentproto.OutilFin) {
	m, err := agentproto.Nouveau(agentproto.TOutilFin, f)
	if err != nil {
		log.Printf("outil %s : %v", f.ID, err)
		return
	}
	limite := time.Now().Add(delaiFin)
	for repli := d.repliMin; ; repli = min(2*repli, d.repliMax) {
		err := d.envoyer(m)
		if err == nil {
			return
		}
		if time.Now().After(limite) {
			log.Printf("outil %s : fin non envoyée : %v", f.ID, err)
			return
		}
		time.Sleep(repli)
	}
}

// errDefinitif: the hub answered, retrying would change nothing.
var errDefinitif = errors.New("refus définitif")

// deposer sends capture chemin to the hub, retrying on network error or
// 5xx (backoff doubled up to repliMax); marked .envoye after the 201.
// Returns true if the hub kept it.
func (d *distant) deposer(id, chemin string) bool {
	limite := time.Now().Add(delaiDepot)
	for repli := d.repliMin; ; repli = min(2*repli, d.repliMax) {
		err := d.deposerUneFois(id, chemin)
		if err == nil {
			if err := os.Rename(chemin, chemin+suffixeEnvoye); err != nil {
				log.Printf("capture %s : %v", id, err)
			}
			return true
		}
		if errors.Is(err, errDefinitif) || errors.Is(err, agentclient.ErrRevoque) || errors.Is(err, os.ErrNotExist) || time.Now().After(limite) {
			log.Printf("capture %s non déposée : %v", id, err)
			return false
		}
		time.Sleep(repli)
	}
}

func (d *distant) deposerUneFois(id, chemin string) error {
	base := d.url()
	if base == "" {
		return agentclient.ErrHorsLigne
	}
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	f, err := os.Open(chemin)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	taille, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if taille > agentproto.TailleMaxCapture {
		return fmt.Errorf("%w : %d octets", errDefinitif, taille)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/captures?outil="+url.QueryEscape(id), io.NopCloser(f))
	if err != nil {
		return err
	}
	req.ContentLength = taille
	req.Header.Set("Authorization", "Bearer "+d.jeton)
	req.Header.Set(agentproto.EnteteSHA256, hex.EncodeToString(h.Sum(nil)))
	req.Header.Set("Content-Type", "application/vnd.tcpdump.pcap")
	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if agentclient.EstRevoque(res) {
		d.revoque()
		return agentclient.ErrRevoque
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	switch {
	case res.StatusCode == http.StatusCreated:
		return nil
	case res.StatusCode >= 500:
		return fmt.Errorf("réponse %d", res.StatusCode)
	}
	// 400, 401, 404, 409 (another capture already kept for this tool), 413.
	return fmt.Errorf("%w : réponse %d", errDefinitif, res.StatusCode)
}
