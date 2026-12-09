package local

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/operations"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Protocole de la socket : une connexion par appel. L'appelant écrit une
// requête JSON sur une ligne, le service répond une ligne ; certains
// appels continuent par un flux :
//   - ouvrir_fichier : le contenu, jusqu'à la fermeture ;
//   - deposer_fichier : l'appelant envoie le contenu après la requête et
//     ferme son côté, la réponse vient ensuite ;
//   - suivre : une ligne {"l": …} par ligne de l'outil, puis {"fin": …} ;
//   - scripts.suivre : une ligne {"e": …} par étape ou {"l": …} par ligne,
//     puis {"fin": …} ;
//   - scripts.deposer : comme deposer_fichier, l'archive du script ;
//   - console : des trames JSON dans les deux sens (trameConsole).
// L'identité ne vient jamais de la requête : l'uid de l'appelant
// (SO_PEERCRED, tech ou root) ouvre la socket, l'appelant est « tech »
// (identiteSSH). Un champ « cle » envoyé par un ancien client est ignoré.

// GroupeSocket est le groupe autorisé sur la socket.
const GroupeSocket = "relais-tech"

// tailleMaxRequete borne une ligne de requête ou de trame.
const tailleMaxRequete = 1 << 20

// errInterdit : l'uid de l'appelant n'est ni tech ni root.
var errInterdit = errors.New("appelant non autorisé")

type requete struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

type reponse struct {
	Erreur string          `json:"erreur,omitempty"`
	Code   string          `json:"code,omitempty"`
	Valeur json.RawMessage `json:"valeur,omitempty"`
}

// Arguments des appels.
type (
	argsAppairer struct{ URL, Code string }
	argsEntrer   struct{ Identifiant, PIN, Origine string }
	argsProfil   struct{ Profil agentproto.Profil }
	argsNom      struct{ Nom string }
	argsWifi     struct{ SSID, MDP string }
	argsFichier  struct{ Dossier, Nom string }
	argsConsole  struct {
		Port         string
		Cols, Lignes int
	}
	argsJournal struct{ Action, Detail string }
	argsCapture struct{ Capture outils.Capture }
	argsScan    struct{ Scan outils.Scan }
	argsPing    struct {
		Cible string
		N     int
	}
	argsResoudre struct{ Nom, Serveur string }
)

// Codes des erreurs connues, pour que errors.Is tienne de part et d'autre
// de la socket.
var codesErreurs = []struct {
	code string
	err  error
}{
	{"refuse", ErrRefuse},
	{"gere_par_le_hub", ErrGereParLeHub},
	{"non_provisionne", ErrNonProvisionne},
	{"existe", ErrExiste},
	{"deja_appaire", errDejaAppaire},
	{"interdit", errInterdit},
	{"trop_d_essais", agent.ErrTropDEssais},
	{"non_supporte", errors.ErrUnsupported},
	{"scripts_indisponible", scripts.ErrIndisponible},
	{"scripts_inconnu", scripts.ErrInconnu},
	{"scripts_refuse", scripts.ErrRefuse},
	{"scripts_occupe", scripts.ErrOccupe},
	{"scripts_signature", scripts.ErrSignature},
	{"scripts_archive", scripts.ErrArchive},
	{"scripts_demande", scripts.ErrDemande},
}

func reponseErreur(err error) reponse {
	r := reponse{Erreur: err.Error()}
	for _, c := range codesErreurs {
		if errors.Is(err, c.err) {
			r.Code = c.code
			break
		}
	}
	return r
}

// erreurDistante est une erreur rendue par le service : son texte, et
// l'erreur connue qu'elle porte.
type erreurDistante struct {
	texte string
	base  error
}

func (e *erreurDistante) Error() string { return e.texte }
func (e *erreurDistante) Unwrap() error { return e.base }

func (r reponse) err() error {
	if r.Erreur == "" && r.Code == "" {
		return nil
	}
	for _, c := range codesErreurs {
		if c.code == r.Code {
			if r.Erreur == c.err.Error() {
				return c.err
			}
			return &erreurDistante{r.Erreur, c.err}
		}
	}
	return errors.New(r.Erreur)
}

// --- Serveur ---

// Servir sert s sur la socket Unix chemin (JSON ligne à ligne), jusqu'à la
// fin de ctx. L'appelant est admis par SO_PEERCRED (tech ou root) et
// servi sous l'identité anonyme tech. La socket est en 0660,
// groupe relais-tech.
func Servir(ctx context.Context, chemin string, s Service) error {
	l, err := net.Listen("unix", chemin)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(chemin, 0o660); err != nil {
		return err
	}
	if g, err := user.LookupGroup(GroupeSocket); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		if err := os.Chown(chemin, -1, gid); err != nil {
			log.Printf("socket locale : groupe %s : %v", GroupeSocket, err)
		}
	}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var en sync.WaitGroup
	defer en.Wait()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		en.Add(1)
		go func() {
			defer en.Done()
			fin := context.AfterFunc(ctx, func() { c.Close() })
			defer fin()
			defer c.Close()
			servirConnexion(ctx, c.(*net.UnixConn), s)
		}()
	}
}

// uidAppelant lit l'uid du processus à l'autre bout de c.
func uidAppelant(c *net.UnixConn) (uint32, error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var errC error
	if err := rc.Control(func(fd uintptr) {
		cred, errC = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if errC != nil {
		return 0, errC
	}
	return cred.Uid, nil
}

// connexion est un appel en cours sur la socket.
type connexion struct {
	ctx context.Context
	c   *net.UnixConn
	r   *bufio.Reader
	s   Service
	id  Identite
}

func (x *connexion) repondre(v any, err error) error {
	r := reponse{}
	if err != nil {
		r = reponseErreur(err)
	} else if v != nil {
		b, errM := json.Marshal(v)
		if errM != nil {
			r = reponseErreur(errM)
		} else {
			r.Valeur = b
		}
	}
	return ecrireLigne(x.c, r)
}

func ecrireLigne(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

func lireLigne(r *bufio.Reader, v any) error {
	var ligne []byte
	for {
		morceau, prefixe, err := r.ReadLine()
		if err != nil {
			return err
		}
		ligne = append(ligne, morceau...)
		if len(ligne) > tailleMaxRequete {
			return errors.New("ligne trop longue")
		}
		if !prefixe {
			break
		}
	}
	return json.Unmarshal(ligne, v)
}

func servirConnexion(ctx context.Context, c *net.UnixConn, s Service) {
	x := &connexion{ctx: ctx, c: c, r: bufio.NewReader(c), s: s}
	uid, err := uidAppelant(c)
	if err != nil || !slices.Contains(uidsAdmis(), uid) {
		x.repondre(nil, errInterdit)
		return
	}
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	var q requete
	if err := lireLigne(x.r, &q); err != nil {
		x.repondre(nil, fmt.Errorf("requête illisible : %w", err))
		return
	}
	c.SetReadDeadline(time.Time{})
	x.id = identiteSSH()
	if err := x.traiter(q); err != nil {
		x.repondre(nil, err)
	}
}

// args lit les arguments de q dans v.
func args[T any](q requete) (T, error) {
	var v T
	if len(q.Args) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(q.Args, &v); err != nil {
		return v, fmt.Errorf("arguments illisibles : %w", err)
	}
	return v, nil
}

// traiter sert la requête q ; une erreur rendue n'a pas encore reçu de
// réponse.
func (x *connexion) traiter(q requete) error {
	s := x.s
	switch q.Op {
	case "etat":
		return x.repondre(s.Etat(), nil)
	case "hub":
		return x.repondre(s.Hub(), nil)
	case "appairer":
		a, err := args[argsAppairer](q)
		if err != nil {
			return err
		}
		ctx, fin := context.WithTimeout(x.ctx, 30*time.Second)
		defer fin()
		return x.repondre(nil, s.Appairer(ctx, a.URL, a.Code))
	case "techniciens":
		return x.repondre(s.Techniciens(), nil)
	case "entrer":
		a, err := args[argsEntrer](q)
		if err != nil {
			return err
		}
		if a.Origine != "local" {
			a.Origine = "ssh"
		}
		// Aucune adresse n'est crue d'un client de la socket : les essais
		// comptent sous son origine.
		id, err := s.EntrerTechnicien(a.Identifiant, a.PIN, a.Origine, "")
		return x.repondre(id, err)
	case "reglages":
		return x.repondre(s.Reglages(), nil)
	case "profils":
		p, e := s.Profils()
		return x.repondre([2]any{p, e}, nil)
	case "enregistrer_profil":
		a, err := args[argsProfil](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, s.EnregistrerProfil(x.id, a.Profil))
	case "activer_profil":
		a, err := args[argsNom](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, s.ActiverProfil(x.id, a.Nom))
	case "confirmer_profil":
		return x.repondre(nil, s.ConfirmerProfil(x.id))
	case "wifi":
		return x.repondre(s.Wifi(), nil)
	case "changer_wifi":
		a, err := args[argsWifi](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, s.ChangerWifiLocal(x.id, a.SSID, a.MDP))
	case "interfaces":
		return x.repondre(s.Interfaces(), nil)
	case "vlans":
		return x.repondre(s.VLANs(), nil)
	case "fichiers":
		a, err := args[argsFichier](q)
		if err != nil {
			return err
		}
		l, err := s.Fichiers(a.Dossier)
		return x.repondre(l, err)
	case "ouvrir_fichier":
		a, err := args[argsFichier](q)
		if err != nil {
			return err
		}
		r, f, err := s.OuvrirFichier(a.Dossier, a.Nom)
		if err != nil {
			return err
		}
		defer r.Close()
		if err := x.repondre(f, nil); err != nil {
			return nil
		}
		io.Copy(x.c, r)
		return nil
	case "deposer_fichier":
		a, err := args[argsFichier](q)
		if err != nil {
			return err
		}
		f, err := s.DeposerFichier(x.id, a.Nom, x.r)
		return x.repondre(f, err)
	case "console":
		a, err := args[argsConsole](q)
		if err != nil {
			return err
		}
		t, err := s.Console(x.id, a.Port, a.Cols, a.Lignes)
		if err != nil {
			return err
		}
		defer t.Close()
		if err := x.repondre(nil, nil); err != nil {
			return nil
		}
		x.console(t)
		return nil
	case "connexion_ssh":
		a, err := args[agentproto.SSHConnexion](q)
		if err != nil {
			return err
		}
		// L'utilisateur et la clé annoncés ne sont pas vérifiables : ignorés.
		a.UtilisateurID, a.Empreinte = 0, ""
		return x.repondre(nil, s.ConnexionSSH(a))
	case "journal":
		a, err := args[argsJournal](q)
		if err != nil {
			return err
		}
		s.Journal(x.id, a.Action, a.Detail)
		return x.repondre(nil, nil)
	}
	if o, ok := strings.CutPrefix(q.Op, "outils."); ok {
		return x.outils(o, q)
	}
	if o, ok := strings.CutPrefix(q.Op, "scripts."); ok {
		return x.scripts(o, q)
	}
	return fmt.Errorf("opération inconnue %q", q.Op)
}

func (x *connexion) outils(op string, q requete) error {
	o := x.s.Outils()
	if o == nil {
		return errors.ErrUnsupported
	}
	switch op {
	case "capturer":
		a, err := args[argsCapture](q)
		if err != nil {
			return err
		}
		id, err := o.Capturer(x.ctx, a.Capture)
		if err == nil {
			x.s.Journal(x.id, "outils.capture", a.Capture.Interface)
		}
		return x.repondre(id, err)
	case "scanner":
		a, err := args[argsScan](q)
		if err != nil {
			return err
		}
		id, err := o.Scanner(x.ctx, a.Scan)
		if err == nil {
			x.s.Journal(x.id, "outils.scan", a.Scan.Cible)
		}
		return x.repondre(id, err)
	case "ping":
		a, err := args[argsPing](q)
		if err != nil {
			return err
		}
		id, err := o.Ping(x.ctx, a.Cible, a.N)
		return x.repondre(id, err)
	case "traceroute":
		a, err := args[argsPing](q)
		if err != nil {
			return err
		}
		id, err := o.Traceroute(x.ctx, a.Cible)
		return x.repondre(id, err)
	case "resoudre":
		a, err := args[argsResoudre](q)
		if err != nil {
			return err
		}
		r, err := o.Resoudre(x.ctx, a.Nom, a.Serveur)
		return x.repondre(r, err)
	case "suivre":
		a, err := args[argsNom](q)
		if err != nil {
			return err
		}
		lignes, resultat, err := o.Suivre(a.Nom)
		if err != nil {
			return err
		}
		if err := x.repondre(nil, nil); err != nil {
			return nil
		}
		for l := range lignes {
			if ecrireLigne(x.c, trameSuivi{L: &l}) != nil {
				return nil
			}
		}
		r := resultat()
		ecrireLigne(x.c, trameSuivi{Fin: &r})
		return nil
	case "arreter":
		a, err := args[argsNom](q)
		if err != nil {
			return err
		}
		return x.repondre(nil, o.Arreter(a.Nom))
	case "liste":
		return x.repondre(o.Liste(), nil)
	}
	return fmt.Errorf("opération inconnue %q", q.Op)
}

// trameSuivi est une ligne d'un outil suivi, ou son résultat.
type trameSuivi struct {
	L   *string          `json:"l,omitempty"`
	Fin *outils.Resultat `json:"fin,omitempty"`
}

// trameConsole circule sur une console : des données (D), ou une commande
// de l'appelant (Op : taille, main, rendre, clavier, break) et sa réponse
// (R).
type trameConsole struct {
	D       []byte `json:"d,omitempty"`
	Op      string `json:"op,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Lignes  int    `json:"lignes,omitempty"`
	R       bool   `json:"r,omitempty"`
	Erreur  string `json:"erreur,omitempty"`
	Clavier bool   `json:"clavier,omitempty"`
}

// console relaie t sur la connexion jusqu'à ce que l'un des deux côtés
// ferme.
func (x *connexion) console(t Terminal) {
	var mu sync.Mutex // écritures sur la connexion
	envoyer := func(tr trameConsole) error {
		mu.Lock()
		defer mu.Unlock()
		return ecrireLigne(x.c, tr)
	}
	sortie := make(chan struct{})
	go func() {
		defer close(sortie)
		buf := make([]byte, 4096)
		for {
			n, err := t.Read(buf)
			if n > 0 && envoyer(trameConsole{D: buf[:n]}) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		<-sortie
		// Console fermée côté boîtier : l'appelant voit la fin.
		x.c.CloseWrite()
	}()
	for {
		var tr trameConsole
		if lireLigne(x.r, &tr) != nil {
			return
		}
		if tr.Op == "" {
			if _, err := t.Write(tr.D); err != nil {
				return
			}
			continue
		}
		var err error
		switch tr.Op {
		case "taille":
			err = t.Taille(tr.Cols, tr.Lignes)
		case "main":
			err = t.PrendreLaMain()
		case "rendre":
			err = t.RendreLaMain()
		case "break":
			err = t.Break()
		case "clavier":
		default:
			err = fmt.Errorf("commande inconnue %q", tr.Op)
		}
		rep := trameConsole{R: true, Clavier: t.Clavier()}
		if err != nil {
			rep.Erreur = err.Error()
		}
		if envoyer(rep) != nil {
			return
		}
	}
}

// --- Client ---

// Client rend le service servi sur la socket chemin, pour le menu SSH.
func Client(chemin string) (Service, error) {
	if _, err := os.Stat(chemin); err != nil {
		return nil, err
	}
	return &client{chemin: chemin}, nil
}

type client struct {
	chemin string
}

var _ Service = (*client)(nil)

// ouvrir envoie la requête op et lit la réponse ; la connexion reste
// ouverte pour un flux.
func (c *client) ouvrir(ctx context.Context, op string, a any, valeur any) (*net.UnixConn, *bufio.Reader, error) {
	var d net.Dialer
	nc, err := d.DialContext(ctx, "unix", c.chemin)
	if err != nil {
		return nil, nil, err
	}
	conn := nc.(*net.UnixConn)
	q := requete{Op: op}
	if a != nil {
		if q.Args, err = json.Marshal(a); err != nil {
			conn.Close()
			return nil, nil, err
		}
	}
	if err := ecrireLigne(conn, q); err != nil {
		conn.Close()
		return nil, nil, err
	}
	r := bufio.NewReader(conn)
	if err := lireReponse(r, valeur); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, r, nil
}

func lireReponse(r *bufio.Reader, valeur any) error {
	var rep reponse
	if err := lireLigne(r, &rep); err != nil {
		return err
	}
	if err := rep.err(); err != nil {
		return err
	}
	if valeur != nil && len(rep.Valeur) > 0 {
		return json.Unmarshal(rep.Valeur, valeur)
	}
	return nil
}

// appeler fait un appel sans flux.
func (c *client) appeler(ctx context.Context, op string, a any, valeur any) error {
	conn, _, err := c.ouvrir(ctx, op, a, valeur)
	if err != nil {
		return err
	}
	return conn.Close()
}

// lire fait un appel sans erreur dans la signature : valeur nulle en cas
// d'échec.
func lire[T any](c *client, op string) T {
	var v T
	if err := c.appeler(context.Background(), op, nil, &v); err != nil {
		var zero T
		return zero
	}
	return v
}

func (c *client) Etat() agentproto.Etat { return lire[agentproto.Etat](c, "etat") }
func (c *client) Hub() EtatHub          { return lire[EtatHub](c, "hub") }

func (c *client) Appairer(ctx context.Context, url, code string) error {
	return c.appeler(ctx, "appairer", argsAppairer{url, code}, nil)
}

func (c *client) Techniciens() []agentproto.Technicien {
	return lire[[]agentproto.Technicien](c, "techniciens")
}

func (c *client) EntrerTechnicien(identifiant, pin, origine, _ string) (Identite, error) {
	var id Identite
	err := c.appeler(context.Background(), "entrer", argsEntrer{identifiant, pin, origine}, &id)
	return id, err
}

// La clé de sécurité n'ouvre que la page web du boîtier : la socket ne
// la porte pas.
func (c *client) CleBranchee() bool { return false }

func (c *client) EntrerParCle(context.Context, string) (Identite, error) {
	return Identite{}, ErrRefuse
}

func (c *client) Reglages() agentproto.Reglages { return lire[agentproto.Reglages](c, "reglages") }

func (c *client) Profils() (agentproto.Profils, agentproto.ProfilEtat) {
	var v struct {
		P agentproto.Profils
		E agentproto.ProfilEtat
	}
	var brut [2]json.RawMessage
	if c.appeler(context.Background(), "profils", nil, &brut) != nil ||
		json.Unmarshal(brut[0], &v.P) != nil || json.Unmarshal(brut[1], &v.E) != nil {
		return agentproto.Profils{}, agentproto.ProfilEtat{}
	}
	return v.P, v.E
}

// Les appels qui prennent une Identite l'ignorent : le service la tire
// de la connexion.

func (c *client) EnregistrerProfil(_ Identite, p agentproto.Profil) error {
	return c.appeler(context.Background(), "enregistrer_profil", argsProfil{p}, nil)
}

func (c *client) ActiverProfil(_ Identite, nom string) error {
	return c.appeler(context.Background(), "activer_profil", argsNom{nom}, nil)
}

func (c *client) ConfirmerProfil(Identite) error {
	return c.appeler(context.Background(), "confirmer_profil", nil, nil)
}

func (c *client) Wifi() agentproto.EtatWifi { return lire[agentproto.EtatWifi](c, "wifi") }

func (c *client) ChangerWifiLocal(_ Identite, ssid, mdp string) error {
	return c.appeler(context.Background(), "changer_wifi", argsWifi{ssid, mdp}, nil)
}

func (c *client) Interfaces() []string    { return lire[[]string](c, "interfaces") }
func (c *client) VLANs() []int            { return lire[[]int](c, "vlans") }
func (c *client) Outils() outils.Outils   { return outilsDistants{c} }
func (c *client) Scripts() scripts.Moteur { return scriptsDistants{c} }

// Operations : le menu (technicien) ne lance pas d'opération préparée,
// c'est le bouton du client sur la page web.
func (c *client) Operations() *operations.Service { return nil }

func (c *client) Fichiers(dossier string) ([]Fichier, error) {
	var l []Fichier
	err := c.appeler(context.Background(), "fichiers", argsFichier{Dossier: dossier}, &l)
	return l, err
}

func (c *client) OuvrirFichier(dossier, nom string) (io.ReadCloser, Fichier, error) {
	var f Fichier
	conn, r, err := c.ouvrir(context.Background(), "ouvrir_fichier", argsFichier{dossier, nom}, &f)
	if err != nil {
		return nil, Fichier{}, err
	}
	return lecteurConnexion{r, conn}, f, nil
}

// lecteurConnexion lit le reste d'un flux et ferme sa connexion.
type lecteurConnexion struct {
	io.Reader
	io.Closer
}

func (c *client) DeposerFichier(_ Identite, nom string, r io.Reader) (Fichier, error) {
	var d net.Dialer
	nc, err := d.DialContext(context.Background(), "unix", c.chemin)
	if err != nil {
		return Fichier{}, err
	}
	conn := nc.(*net.UnixConn)
	defer conn.Close()
	b, err := json.Marshal(argsFichier{Dossier: "echange", Nom: nom})
	if err != nil {
		return Fichier{}, err
	}
	if err := ecrireLigne(conn, requete{Op: "deposer_fichier", Args: b}); err != nil {
		return Fichier{}, err
	}
	// Refusé d'emblée, le service répond sans lire : la réponse compte
	// plus que l'erreur d'écriture.
	_, errCopie := io.Copy(conn, r)
	conn.CloseWrite()
	var f Fichier
	if err := lireReponse(bufio.NewReader(conn), &f); err != nil {
		return Fichier{}, err
	}
	if errCopie != nil {
		return Fichier{}, errCopie
	}
	return f, nil
}

func (c *client) Console(_ Identite, port string, cols, lignes int) (Terminal, error) {
	conn, r, err := c.ouvrir(context.Background(), "console", argsConsole{port, cols, lignes}, nil)
	if err != nil {
		return nil, err
	}
	t := &terminalDistant{conn: conn, reponses: make(chan trameConsole, 1), donnees: make(chan []byte, 16), fini: make(chan struct{})}
	go t.lire(r)
	return t, nil
}

func (c *client) ConnexionSSH(s agentproto.SSHConnexion) error {
	return c.appeler(context.Background(), "connexion_ssh", s, nil)
}

func (c *client) Journal(_ Identite, action, detail string) {
	c.appeler(context.Background(), "journal", argsJournal{action, detail}, nil)
}

// terminalDistant est une console ouverte par la socket.
type terminalDistant struct {
	conn     *net.UnixConn
	ecriture sync.Mutex // une trame à la fois
	commande sync.Mutex // une commande en attente de réponse à la fois
	reponses chan trameConsole
	donnees  chan []byte
	reste    []byte
	fini     chan struct{}
	unefois  sync.Once
}

func (t *terminalDistant) lire(r *bufio.Reader) {
	defer close(t.donnees)
	defer t.unefois.Do(func() { close(t.fini) })
	for {
		var tr trameConsole
		if lireLigne(r, &tr) != nil {
			return
		}
		if tr.R {
			t.reponses <- tr
			continue
		}
		if len(tr.D) > 0 {
			t.donnees <- tr.D
		}
	}
}

func (t *terminalDistant) Read(b []byte) (int, error) {
	if len(t.reste) == 0 {
		d, ok := <-t.donnees
		if !ok {
			return 0, io.EOF
		}
		t.reste = d
	}
	n := copy(b, t.reste)
	t.reste = t.reste[n:]
	return n, nil
}

func (t *terminalDistant) envoyer(tr trameConsole) error {
	t.ecriture.Lock()
	defer t.ecriture.Unlock()
	return ecrireLigne(t.conn, tr)
}

func (t *terminalDistant) Write(b []byte) (int, error) {
	if err := t.envoyer(trameConsole{D: b}); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (t *terminalDistant) Close() error { return t.conn.Close() }

// commander envoie une commande et attend sa réponse.
func (t *terminalDistant) commander(tr trameConsole) (trameConsole, error) {
	t.commande.Lock()
	defer t.commande.Unlock()
	if err := t.envoyer(tr); err != nil {
		return trameConsole{}, err
	}
	select {
	case r := <-t.reponses:
		if r.Erreur != "" {
			return r, errors.New(r.Erreur)
		}
		return r, nil
	case <-t.fini:
		return trameConsole{}, io.EOF
	}
}

func (t *terminalDistant) Taille(cols, lignes int) error {
	_, err := t.commander(trameConsole{Op: "taille", Cols: cols, Lignes: lignes})
	return err
}
func (t *terminalDistant) PrendreLaMain() error {
	_, err := t.commander(trameConsole{Op: "main"})
	return err
}
func (t *terminalDistant) RendreLaMain() error {
	_, err := t.commander(trameConsole{Op: "rendre"})
	return err
}
func (t *terminalDistant) Clavier() bool {
	r, err := t.commander(trameConsole{Op: "clavier"})
	return err == nil && r.Clavier
}
func (t *terminalDistant) Break() error {
	_, err := t.commander(trameConsole{Op: "break"})
	return err
}

// outilsDistants sont les outils du boîtier vus par la socket.
type outilsDistants struct{ c *client }

func (o outilsDistants) Capturer(ctx context.Context, c outils.Capture) (string, error) {
	var id string
	return id, o.c.appeler(ctx, "outils.capturer", argsCapture{c}, &id)
}

func (o outilsDistants) Scanner(ctx context.Context, s outils.Scan) (string, error) {
	var id string
	return id, o.c.appeler(ctx, "outils.scanner", argsScan{s}, &id)
}

func (o outilsDistants) Ping(ctx context.Context, cible string, n int) (string, error) {
	var id string
	return id, o.c.appeler(ctx, "outils.ping", argsPing{cible, n}, &id)
}

func (o outilsDistants) Traceroute(ctx context.Context, cible string) (string, error) {
	var id string
	return id, o.c.appeler(ctx, "outils.traceroute", argsPing{Cible: cible}, &id)
}

func (o outilsDistants) Resoudre(ctx context.Context, nom, serveur string) (outils.Resultat, error) {
	var r outils.Resultat
	return r, o.c.appeler(ctx, "outils.resoudre", argsResoudre{nom, serveur}, &r)
}

func (o outilsDistants) Suivre(id string) (<-chan string, func() outils.Resultat, error) {
	conn, r, err := o.c.ouvrir(context.Background(), "outils.suivre", argsNom{id}, nil)
	if err != nil {
		return nil, nil, err
	}
	lignes := make(chan string)
	var res outils.Resultat
	go func() {
		defer close(lignes)
		defer conn.Close()
		for {
			var tr trameSuivi
			if lireLigne(r, &tr) != nil {
				return
			}
			if tr.Fin != nil {
				res = *tr.Fin
				return
			}
			if tr.L != nil {
				lignes <- *tr.L
			}
		}
	}()
	// resultat se lit une fois le canal fermé.
	return lignes, func() outils.Resultat { return res }, nil
}

func (o outilsDistants) Arreter(id string) error {
	return o.c.appeler(context.Background(), "outils.arreter", argsNom{id}, nil)
}

func (o outilsDistants) Liste() []outils.Resultat {
	var l []outils.Resultat
	o.c.appeler(context.Background(), "outils.liste", nil, &l)
	return l
}
