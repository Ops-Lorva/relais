// Package distant pilote les outils du boîtier depuis le hub : outil.lancer
// et outil.arreter arrivent par le lien agent, la sortie repart en
// outil.ligne puis outil.fin ; une capture est déposée au hub par
// POST /agent/v1/captures. Mêmes validations et limites que les outils
// lancés sur le boîtier.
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

// Limites des messages vers le hub (512 Kio par message, échappement JSON
// compris).
const (
	// periodeLignes : 50 outil.ligne par seconde au plus ; les lignes
	// arrivées entre deux sont regroupées.
	periodeLignes = time.Second / 50
	// octetsMessage borne les lignes d'un outil.ligne et d'un outil.fin.
	octetsMessage = 64 << 10
	// lignesFin : lignes gardées dans outil.fin.
	lignesFin = 200
	// delaiDepot : passé ce délai, un dépôt de capture est abandonné (le
	// hub clôt l'exécution 20 min après la fin prévue de la capture).
	delaiDepot = 20 * time.Minute
	// delaiFin : passé ce délai hors ligne, outil.fin est abandonné.
	delaiFin = 30 * time.Minute
	// suffixeEnvoye marque une capture déposée : rien n'est jamais
	// supprimé, et outils ne liste plus le fichier.
	suffixeEnvoye = ".envoye"
)

// Brancher ajoute à c.Gestionnaires (déjà posé, avant c.Executer) le
// traitement des messages outil.* par o. client dépose les captures (nil :
// client par défaut) sur la base /agent/v1 rendue par url à chaque dépôt,
// avec le jeton c.Jeton ; les captures sont lues dans le dossier d'état
// de c.CheminEtat. Tout passe par la connexion courante de c, tunnel ou
// secours.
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

// distant relaie les outils lancés par le hub.
type distant struct {
	o       outils.Outils
	envoyer func(agentproto.Message) error
	jeton   string
	http    *http.Client
	url     func() string
	dossier string // état de l'agent : captures sous outils.DossierCaptures
	revoque func()

	// Remplacés en test.
	periodeLignes      time.Duration
	repliMin, repliMax time.Duration

	mu      sync.Mutex
	enCours map[string]*execution // par ID du hub
}

// execution est un outil lancé par le hub : son ID local une fois lancé,
// et un arrêt demandé avant.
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

// lancer traite outil.lancer. Le lien agent attend le retour des
// gestionnaires : tout se fait en tâche de fond. Un ID déjà en cours est
// ignoré.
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

// arreter traite outil.arreter ; un ID inconnu ou fini est ignoré.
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

// executer lance l, relaie sa sortie, dépose la capture, puis envoie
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

// demarrer valide les paramètres du hub et lance l'outil ; les règles
// sont celles d'outils, seules les conversions sont faites ici.
func (d *distant) demarrer(ctx context.Context, l agentproto.OutilLancer) (string, error) {
	p := l.Params
	// Jamais d'option glissée en argument, quoi qu'outils en dise.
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

// relayer envoie les lignes en outil.ligne jusqu'à la fermeture du canal :
// un message par période au plus, les lignes en attente regroupées
// (séparées par \n). Hors ligne, les lignes sont perdues : outil.fin
// porte les dernières.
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
				return // le reste à la période suivante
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

// prendre rend les premières lignes de l (une au moins, tronquée au
// besoin) tant qu'elles tiennent dans octets, et le reste.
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

// lignesDe rend un canal fermé portant l.
func lignesDe(l []string) <-chan string {
	c := make(chan string, len(l))
	for _, x := range l {
		c <- x
	}
	close(c)
	return c
}

// resultat convertit le résultat d'outils pour outil.fin : les dernières
// lignes seulement, sous la limite d'un message.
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

// finir envoie outil.fin, en attendant le lien au hub s'il est coupé.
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

// errDefinitif : le hub a répondu, recommencer ne changerait rien.
var errDefinitif = errors.New("refus définitif")

// deposer envoie la capture chemin au hub, en recommençant sur erreur
// réseau ou 5xx (repli doublé jusqu'à repliMax) ; marquée .envoye après
// le 201. Rend vrai si le hub l'a gardée.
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
	// 400, 401, 404, 409 (une autre capture déjà gardée pour cet outil),
	// 413.
	return fmt.Errorf("%w : réponse %d", errDefinitif, res.StatusCode)
}
