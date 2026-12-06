package console

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Terminal SSH du hub vers une adresse déclarée d'un boîtier (agent
// 0.7.0). Le client SSH tourne dans le hub ; ses octets passent par un
// flux tcp du boîtier vers l'adresse (agentproto.CibleAdresse). Les
// secrets d'un identifiant du coffre ne quittent jamais le hub ; une
// saisie à la main est lue dans le terminal, le mot de passe sans écho, et
// rien n'en est gardé. Seule la sortie de l'équipement est enregistrée.

var (
	// delaiPoignee borne l'échange de clés et l'authentification, hors du
	// temps passé à taper un mot de passe demandé par le hub.
	delaiPoignee = 20 * time.Second
	// delaiSaisie borne chaque saisie demandée par le hub.
	delaiSaisie = 2 * time.Minute
)

const (
	// tailleSaisie borne une saisie (utilisateur, mot de passe).
	tailleSaisie = 256
	// fileEntree borne les frappes en attente pendant la poignée de main ;
	// au-delà, elles sont perdues plutôt que de bloquer le navigateur.
	fileEntree = 256
	// toursClavier borne les questions keyboard-interactive d'un serveur.
	toursClavier = 3
)

// Anciens algorithmes admis pour ce seul client (jamais pour le bastion
// ni ailleurs dans le produit) : ceux des IOS anciens, qui n'offrent
// qu'eux. Ils sont proposés après tous les algorithmes que x/crypto tient
// pour sûrs : un équipement récent négocie toujours un algorithme sûr.
// Rien de plus ancien (diffie-hellman-group1-sha1, 3des-cbc, arcfour).
// Leur usage est journalisé (console.audit.ssh_legacy).
var (
	anciensKex          = []string{ssh.InsecureKeyExchangeDH14SHA1}
	anciensChiffrements = []string{ssh.InsecureCipherAES128CBC}
	anciensAlgosCleHote = []string{ssh.KeyAlgoRSA}
)

// algorithmesSSH rend les algorithmes du client : les sûrs de x/crypto,
// dans son ordre, puis les anciens admis.
func algorithmesSSH() ssh.Algorithms {
	s := ssh.SupportedAlgorithms()
	return ssh.Algorithms{
		KeyExchanges: append(s.KeyExchanges, anciensKex...),
		Ciphers:      append(s.Ciphers, anciensChiffrements...),
		MACs:         s.MACs,
		HostKeys:     append(s.HostKeys, anciensAlgosCleHote...),
	}
}

// anciensNegocies rend les anciens algorithmes négociés, vide sinon.
func anciensNegocies(n ssh.NegotiatedAlgorithms) []string {
	var l []string
	for _, a := range []string{n.KeyExchange, n.HostKey, n.Read.Cipher, n.Write.Cipher} {
		if (slices.Contains(anciensKex, a) || slices.Contains(anciensChiffrements, a) || slices.Contains(anciensAlgosCleHote, a)) && !slices.Contains(l, a) {
			l = append(l, a)
		}
	}
	return l
}

// algosPourCle rend les algorithmes de clé d'hôte à demander quand une
// clé est retenue : ceux de son type seul, pour que l'équipement présente
// la clé connue plutôt qu'une autre qu'il aurait aussi.
func algosPourCle(cle string) []string {
	p, _, _, _, err := ssh.ParseAuthorizedKey([]byte(cle))
	if err != nil {
		return nil
	}
	if p.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA}
	}
	return []string{p.Type()}
}

// paramSSH accompagne une Cible de type ssh. apercu (utilisateur, secrets
// présents) est lu à l'ouverture ; secrets n'est descellé qu'après la clé
// d'hôte vérifiée et vidé dès l'authentification faite ; nil pour une
// saisie à la main.
type paramSSH struct {
	adresse       netip.AddrPort
	identifiant   string // nom de l'identifiant du coffre ; "" : saisie à la main
	idIdentifiant int64
	apercu        identifiants.Apercu
	secrets       map[string]string
}

// finSSH est l'erreur rendue par la lecture d'un flux SSH fini : son
// motif, traduit pour chaque navigateur.
type finSSH struct{ m motif }

func (e *finSSH) Error() string { return "console: ssh : " + e.m.cle }

var (
	errCleChangee   = errors.New("console: clé d'hôte changée")
	errSaisieAnnule = errors.New("console: saisie annulée")
	errSaisieDelai  = errors.New("console: délai de saisie dépassé")
	errFluxFerme    = errors.New("console: flux fermé")
	errCoffre       = errors.New("console: identifiant du coffre illisible")
	errCleIllisible = errors.New("console: clé illisible") // jamais l'erreur de lecture : elle pourrait citer la clé
)

// actifsSSH compte les flux SSH dont la goroutine tourne encore.
var actifsSSH atomic.Int64

func fluxSSHActifs() int64 { return actifsSSH.Load() }

// fluxSSH est le terminal d'une session SSH vue comme un agentproto.Flux :
// la salle lit la sortie (invites du hub puis sortie de l'équipement) et y
// écrit les frappes. Tout se fait dans executer, une goroutine qui rend la
// main à la fin de la session, à la fermeture du flux ou sur erreur.
type fluxSSH struct {
	d       *app.Deps
	cible   Cible
	ouvreur *app.Utilisateur
	langue  string

	sortieL *io.PipeReader
	sortieE *io.PipeWriter
	entree  chan []byte
	fin     chan struct{} // fermé par Close
	finUne  sync.Once
	fini    chan struct{} // fermé quand executer a rendu la main

	cleVerifiee atomic.Bool // clé d'hôte acceptée (retenue ou connue)
	cleChangee  atomic.Bool
	coffreKO    atomic.Bool  // identifiant du coffre illisible ou retiré
	cleKO       atomic.Bool  // clé privée du coffre illisible
	expire      atomic.Bool  // délai de poignée de main dépassé
	saisie      atomic.Value // erreur d'une saisie (errSaisie…)

	mu       sync.Mutex
	tcp      agentproto.Flux
	client   *ssh.Client
	session  *ssh.Session
	minuteur *time.Timer
	cols     int
	lignes   int
	reste    []byte // frappes reçues après une saisie, pour l'équipement
}

// ouvrirSSH rend le flux de la session SSH de la cible et lance son
// établissement : rien n'est attendu ici, les refus arrivent en fin de
// lecture (finSSH).
func ouvrirSSH(d *app.Deps, c Cible, u *app.Utilisateur, langue string, cols, lignes int) *fluxSSH {
	r, w := io.Pipe()
	f := &fluxSSH{d: d, cible: c, ouvreur: u, langue: langue, sortieL: r, sortieE: w, entree: make(chan []byte, fileEntree),
		fin: make(chan struct{}), fini: make(chan struct{}), cols: cols, lignes: lignes}
	actifsSSH.Add(1)
	go func() {
		defer actifsSSH.Add(-1)
		defer close(f.fini)
		f.executer()
	}()
	return f
}

func (f *fluxSSH) Read(p []byte) (int, error) { return f.sortieL.Read(p) }

// Write passe les frappes à la saisie en cours ou à l'équipement ; il ne
// bloque jamais.
func (f *fluxSSH) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	select {
	case <-f.fin:
		return 0, io.ErrClosedPipe
	case f.entree <- append([]byte(nil), p...):
	default:
		log.Printf("console: ssh %s : frappes perdues", f.cible.ssh.adresse)
	}
	return len(p), nil
}

// Close ferme la session, le flux tcp et la sortie ; executer rend la main
// aussitôt.
func (f *fluxSSH) Close() error {
	f.finUne.Do(func() {
		close(f.fin)
		f.mu.Lock()
		tcp, client, m := f.tcp, f.client, f.minuteur
		f.mu.Unlock()
		if m != nil {
			m.Stop()
		}
		if client != nil {
			client.Close()
		}
		if tcp != nil {
			tcp.Close()
		}
		f.sortieL.CloseWithError(io.ErrClosedPipe)
		f.sortieE.CloseWithError(io.ErrClosedPipe)
	})
	return nil
}

// Taille change la taille du terminal distant.
func (f *fluxSSH) Taille(cols, lignes int) error {
	f.mu.Lock()
	f.cols, f.lignes = cols, lignes
	s := f.session
	f.mu.Unlock()
	if s == nil {
		return nil
	}
	return s.WindowChange(lignes, cols)
}

// Break est sans effet : le terminal SSH n'a pas de break série.
func (f *fluxSSH) Break() error { return nil }

// ferme dit si Close a été appelé.
func (f *fluxSSH) ferme() bool {
	select {
	case <-f.fin:
		return true
	default:
		return false
	}
}

func (f *fluxSSH) t(cle string, args ...any) string { return i18n.T(f.langue, cle, args...) }

// ecrire envoie un texte du hub au terminal.
func (f *fluxSSH) ecrire(s string) { f.sortieE.Write([]byte(s)) }

// terminer clôt la sortie sur le motif m : la salle le lit en fin de flux.
func (f *fluxSSH) terminer(cle string, args ...any) {
	f.sortieE.CloseWithError(&finSSH{motif{cle, args}})
}

// executer établit la session puis relaie jusqu'à sa fin.
func (f *fluxSSH) executer() {
	p := f.cible.ssh
	defer func() { clear(p.secrets) }()
	defer f.fermerConnexion()
	adresse := p.adresse.Addr().String()

	// L'adresse est relue : retirée ou clé changée depuis la page, rien ne
	// part.
	ctx, annuler := context.WithTimeout(context.Background(), delaiOuverture)
	a, err := connexions.AdresseDeclaree(ctx, f.d, f.cible.BoitierID, f.cible.Port)
	annuler()
	switch {
	case err != nil:
		log.Printf("console: ssh %s (boîtier %d) : %v", adresse, f.cible.BoitierID, err)
		f.terminer("console.end.ssh_unreachable", adresse)
		return
	case a.CleVue != "":
		f.terminer("console.end.ssh_host_key", adresse)
		return
	}

	manuel := p.identifiant == ""
	user := p.apercu.Utilisateur
	if manuel {
		s, err := f.demander(f.t("console.ssh.user"), true)
		if err != nil {
			f.finirSaisie(err)
			return
		}
		user = strings.TrimSpace(s)
	}
	if user == "" {
		f.terminer("console.end.ssh_no_user")
		return
	}
	methodes := f.methodes(manuel, user)

	f.ecrire(f.t("console.ssh.connecting", adresse) + "\r\n")
	ctx, annuler = context.WithTimeout(context.Background(), delaiOuverture)
	tcp, err := f.d.Agents.OuvrirFlux(ctx, f.cible.BoitierID, agentproto.OuvrirFlux{Type: agentproto.TypeTCP,
		Cible: agentproto.CibleAdresse(p.adresse.Addr(), p.adresse.Port())})
	annuler()
	if err != nil {
		log.Printf("console: ssh %s (boîtier %d) : %v", adresse, f.cible.BoitierID, err)
		f.terminer("console.end.ssh_unreachable", adresse)
		return
	}
	f.mu.Lock()
	if f.ferme() {
		f.mu.Unlock()
		tcp.Close()
		return
	}
	f.tcp = tcp
	f.minuteur = time.AfterFunc(delaiPoignee, func() {
		f.expire.Store(true)
		tcp.Close()
	})
	f.mu.Unlock()

	algos := algorithmesSSH()
	cfg := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: algos.KeyExchanges, Ciphers: algos.Ciphers, MACs: algos.MACs},
		User:              user,
		Auth:              methodes,
		HostKeyCallback:   f.verifierCle(a),
		HostKeyAlgorithms: algos.HostKeys,
		BannerCallback: func(m string) error {
			f.ecrire(strings.ReplaceAll(strings.ReplaceAll(m, "\r\n", "\n"), "\n", "\r\n"))
			return nil
		},
	}
	if a.CleHote != "" {
		cfg.HostKeyAlgorithms = algosPourCle(a.CleHote)
	}
	conn := &connFlux{Flux: tcp, distante: net.TCPAddrFromAddrPort(p.adresse)}
	c, chans, reqs, err := ssh.NewClientConn(conn, p.adresse.String(), cfg)
	f.arreterMinuteur()
	clear(p.secrets)
	if err != nil {
		cle, args := f.classer(err, conn)
		log.Printf("console: ssh %s (boîtier %d) : %s", adresse, f.cible.BoitierID, cle)
		f.terminer(cle, args...)
		return
	}
	client := ssh.NewClient(c, chans, reqs)
	f.mu.Lock()
	f.client = client
	f.mu.Unlock()
	if f.ferme() {
		return
	}
	if l := anciensNegocies(c.(ssh.AlgorithmsConnMetadata).Algorithms()); len(l) > 0 {
		f.journaliser("console.audit.ssh_legacy", p.adresse.String()+" · "+strings.Join(l, ", "))
	}
	f.relayer(client, conn)
}

// relayer ouvre le shell distant et le relie au terminal jusqu'à la fin.
func (f *fluxSSH) relayer(client *ssh.Client, conn *connFlux) {
	s, err := client.NewSession()
	if err != nil {
		f.terminer(f.motifPerte(nil, conn))
		return
	}
	defer s.Close()
	f.mu.Lock()
	cols, lignes := f.cols, f.lignes
	f.mu.Unlock()
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := s.RequestPty("xterm-256color", lignes, cols, modes); err != nil {
		f.terminer(f.motifPerte(nil, conn))
		return
	}
	stdin, err := s.StdinPipe()
	if err != nil {
		f.terminer(f.motifPerte(nil, conn))
		return
	}
	s.Stdout, s.Stderr = f.sortieE, f.sortieE
	if err := s.Shell(); err != nil {
		f.terminer(f.motifPerte(nil, conn))
		return
	}
	f.mu.Lock()
	f.session = s
	c2, l2 := f.cols, f.lignes
	f.mu.Unlock()
	if c2 != cols || l2 != lignes {
		s.WindowChange(l2, c2)
	}
	finie := make(chan struct{})
	entree := make(chan struct{})
	go func() {
		defer close(entree)
		f.relayerEntree(stdin, finie)
	}()
	err = s.Wait()
	close(finie)
	<-entree
	if f.ferme() {
		return
	}
	cle := f.motifPerte(err, conn)
	f.terminer(cle)
}

// relayerEntree passe les frappes à l'équipement jusqu'à la fin de la
// session ou du flux.
func (f *fluxSSH) relayerEntree(stdin io.Writer, finie <-chan struct{}) {
	f.mu.Lock()
	reste := f.reste
	f.reste = nil
	f.mu.Unlock()
	if len(reste) > 0 {
		if _, err := stdin.Write(reste); err != nil {
			return
		}
	}
	for {
		select {
		case p := <-f.entree:
			if _, err := stdin.Write(p); err != nil {
				return
			}
		case <-finie:
			return
		case <-f.fin:
			return
		}
	}
}

// motifPerte rend le motif de fin d'une session établie : terminée
// normalement (statut de sortie, ou flux du boîtier fini par
// l'équipement), sinon perdue (lien avec le boîtier coupé).
func (f *fluxSSH) motifPerte(err error, conn *connFlux) string {
	var sortie *ssh.ExitError
	if err == nil || errors.As(err, &sortie) {
		return "console.end.ssh_closed"
	}
	if r := raisonFlux(conn.Flux); r != "" {
		if r == agentproto.RaisonFinFlux {
			return "console.end.ssh_closed"
		}
		return "console.end.ssh_lost"
	}
	if e := conn.erreur(); e != nil && !errors.Is(e, io.EOF) {
		return "console.end.ssh_lost"
	}
	if errors.As(err, new(*ssh.ExitMissingError)) {
		return "console.end.ssh_closed"
	}
	return "console.end.ssh_lost"
}

// classer rend le motif d'un échec de la poignée de main. Jamais le texte
// de l'erreur : il pourrait citer ce que l'équipement a renvoyé.
func (f *fluxSSH) classer(err error, conn *connFlux) (string, []any) {
	adresse := f.cible.ssh.adresse.Addr().String()
	switch {
	case f.cleChangee.Load():
		return "console.end.ssh_host_key", []any{adresse}
	case f.coffreKO.Load():
		return "console.error.not_found", nil
	case f.cleKO.Load():
		return "console.end.ssh_key_unreadable", nil
	case f.saisie.Load() != nil:
		if f.saisie.Load().(error) == errSaisieAnnule {
			return "console.end.ssh_cancelled", nil
		}
		return "console.end.ssh_input_timeout", nil
	case f.expire.Load():
		return "console.end.ssh_timeout", []any{adresse}
	case strings.Contains(err.Error(), "no common algorithm"):
		return "console.end.ssh_algorithms", []any{adresse}
	case f.cleVerifiee.Load() && strings.Contains(err.Error(), "unable to authenticate"):
		return "console.end.ssh_auth", []any{adresse}
	}
	return f.motifPerte(errFluxFerme, conn), nil
}

// finirSaisie termine sur une saisie annulée, dépassée ou interrompue.
func (f *fluxSSH) finirSaisie(err error) {
	switch err {
	case errSaisieAnnule:
		f.terminer("console.end.ssh_cancelled")
	case errSaisieDelai:
		f.terminer("console.end.ssh_input_timeout")
	}
}

func (f *fluxSSH) arreterMinuteur() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.minuteur != nil {
		f.minuteur.Stop()
	}
}

// suspendre arrête le délai de poignée de main pendant une saisie ;
// reprendre le relance. Un délai déjà échu reste échu.
func (f *fluxSSH) suspendre() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.minuteur == nil || f.minuteur.Stop()
}

func (f *fluxSSH) reprendre() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.minuteur != nil {
		f.minuteur.Reset(delaiPoignee)
	}
}

// fermerConnexion ferme client et flux tcp en fin d'executer.
func (f *fluxSSH) fermerConnexion() {
	f.mu.Lock()
	tcp, client := f.tcp, f.client
	f.mu.Unlock()
	if client != nil {
		client.Close()
	}
	if tcp != nil {
		tcp.Close()
	}
}

// methodes rend les méthodes d'authentification : clé puis mot de passe
// du coffre, ou mot de passe demandé dans le terminal (trois essais).
// Celles du coffre lisent les secrets au moment de s'authentifier, donc
// après la clé d'hôte vérifiée (verifierCle).
func (f *fluxSSH) methodes(manuel bool, user string) []ssh.AuthMethod {
	if manuel {
		essais := 0
		mdp := ssh.PasswordCallback(func() (string, error) {
			essais++
			if essais > 1 {
				f.ecrire(f.t("console.ssh.retry") + "\r\n")
			}
			return f.demanderPendantPoignee(f.t("console.ssh.password"), false)
		})
		tours := 0
		clavier := ssh.KeyboardInteractive(func(nom, instruction string, questions []string, echos []bool) ([]string, error) {
			if tours++; tours > toursClavier {
				return nil, errors.New("console: trop de questions")
			}
			if instruction != "" {
				f.ecrire(strings.ReplaceAll(instruction, "\n", "\r\n") + "\r\n")
			}
			reponses := make([]string, len(questions))
			for i, q := range questions {
				r, err := f.demanderPendantPoignee(q, echos[i])
				if err != nil {
					return nil, err
				}
				reponses[i] = r
			}
			return reponses, nil
		})
		return []ssh.AuthMethod{ssh.RetryableAuthMethod(mdp, 3), clavier}
	}
	p := f.cible.ssh
	var l []ssh.AuthMethod
	if p.apercu.Cle {
		l = append(l, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			s, err := ssh.ParsePrivateKey([]byte(p.secrets[agentproto.ChampCleSSH]))
			if err != nil {
				f.cleKO.Store(true)
				return nil, errCleIllisible
			}
			return []ssh.Signer{s}, nil
		}))
	}
	if p.apercu.MotDePasse {
		l = append(l, ssh.PasswordCallback(func() (string, error) { return p.secrets[agentproto.ChampPass], nil }))
		tours := 0
		l = append(l, ssh.KeyboardInteractive(func(nom, instruction string, questions []string, echos []bool) ([]string, error) {
			if tours++; tours > toursClavier {
				return nil, errors.New("console: trop de questions")
			}
			reponses := make([]string, len(questions))
			for i := range questions {
				reponses[i] = p.secrets[agentproto.ChampPass]
				if echos[i] {
					reponses[i] = user
				}
			}
			return reponses, nil
		}))
	}
	return l
}

// verifierCle rend le contrôle de la clé d'hôte : la première présentée
// est retenue (confiance au premier usage) ; une autre que la retenue
// bloque la connexion avant toute authentification, et est notée pour
// qu'un admin l'accepte. La clé acceptée, l'identifiant du coffre est
// descellé (journal.credential_used) : jamais pour un hôte refusé.
func (f *fluxSSH) verifierCle(a connexions.AdresseSSH) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, k ssh.PublicKey) error {
		texte := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
		ctx, annuler := context.WithTimeout(context.Background(), delaiOuverture)
		defer annuler()
		retenue, err := connexions.RetenirCleHote(ctx, f.d, a.ID, texte)
		if err != nil {
			return err
		}
		cible := f.cible.ssh.adresse.String()
		if retenue == texte {
			if a.CleHote == "" {
				f.journaliser("console.audit.ssh_host_key_trusted", cible+" · "+ssh.FingerprintSHA256(k))
			}
			f.cleVerifiee.Store(true)
			return f.ouvrirSecrets(ctx)
		}
		f.cleChangee.Store(true)
		if err := connexions.NoterCleVue(ctx, f.d, a.ID, texte); err != nil {
			log.Printf("console: ssh %s : clé vue : %v", cible, err)
		}
		f.journaliser("console.audit.ssh_host_key_changed", cible+" · "+connexions.Empreinte(retenue)+" → "+ssh.FingerprintSHA256(k))
		return errCleChangee
	}
}

func (f *fluxSSH) journaliser(action, detail string) {
	id := f.cible.BoitierID
	if err := journal.Ecrire(context.Background(), f.d.DB, &f.ouvreur.ID, f.ouvreur.Nom, &id, action, detail); err != nil {
		log.Printf("console: journal : %v", err)
	}
}

// demanderPendantPoignee demande une saisie, délai de poignée de main
// suspendu ; l'erreur de saisie est retenue pour le motif de fin.
func (f *fluxSSH) demanderPendantPoignee(question string, echo bool) (string, error) {
	if !f.suspendre() {
		return "", errFluxFerme
	}
	defer f.reprendre()
	s, err := f.demander(question, echo)
	if err != nil {
		f.saisie.Store(err)
	}
	return s, err
}

// demander écrit question et lit une ligne au clavier, avec écho ou sans.
// Retour arrière et Ctrl+U corrigent, Ctrl+C annule, les séquences
// d'échappement sont ignorées. Les frappes qui suivent la ligne sont
// gardées pour l'équipement.
func (f *fluxSSH) demander(question string, echo bool) (string, error) {
	f.ecrire(question)
	delai := time.NewTimer(delaiSaisie)
	defer delai.Stop()
	var ligne []byte
	defer func() { clear(ligne) }()
	for {
		f.mu.Lock()
		p := f.reste
		f.reste = nil
		f.mu.Unlock()
		if p == nil {
			select {
			case p = <-f.entree:
			case <-f.fin:
				return "", errFluxFerme
			case <-delai.C:
				f.ecrire("\r\n")
				return "", errSaisieDelai
			}
		}
		for i := 0; i < len(p); i++ {
			b := p[i]
			switch {
			case b == '\r' || b == '\n':
				if b == '\r' && i+1 < len(p) && p[i+1] == '\n' {
					i++
				}
				if i+1 < len(p) {
					f.mu.Lock()
					f.reste = append([]byte(nil), p[i+1:]...)
					f.mu.Unlock()
				}
				clear(p)
				f.ecrire("\r\n")
				return string(ligne), nil
			case b == 3:
				clear(p)
				f.ecrire("^C\r\n")
				return "", errSaisieAnnule
			case b == 0x7f || b == 8:
				if len(ligne) > 0 {
					_, n := utf8.DecodeLastRune(ligne)
					clear(ligne[len(ligne)-n:])
					ligne = ligne[:len(ligne)-n]
					if echo {
						f.ecrire("\b \b")
					}
				}
			case b == 0x15:
				if echo {
					f.ecrire(strings.Repeat("\b \b", utf8.RuneCount(ligne)))
				}
				clear(ligne)
				ligne = ligne[:0]
			case b == 0x1b:
				if i+1 < len(p) && (p[i+1] == '[' || p[i+1] == 'O') {
					i += 2
					for i < len(p) && (p[i] < 0x40 || p[i] > 0x7e) {
						i++
					}
				}
			case b < 0x20:
			default:
				if len(ligne) < tailleSaisie {
					ligne = append(ligne, b)
					if echo {
						f.sortieE.Write([]byte{b})
					}
				}
			}
		}
		clear(p)
	}
}

// connFlux présente un flux tcp du boîtier comme une net.Conn à x/crypto
// (sans échéances : les délais sont tenus par fluxSSH) et garde la
// première erreur de lecture.
type connFlux struct {
	agentproto.Flux
	distante net.Addr

	mu  sync.Mutex
	err error
}

func (c *connFlux) Read(p []byte) (int, error) {
	n, err := c.Flux.Read(p)
	if err != nil {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
	}
	return n, err
}

func (c *connFlux) erreur() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *connFlux) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *connFlux) RemoteAddr() net.Addr             { return c.distante }
func (c *connFlux) SetDeadline(time.Time) error      { return nil }
func (c *connFlux) SetReadDeadline(time.Time) error  { return nil }
func (c *connFlux) SetWriteDeadline(time.Time) error { return nil }

// erreurSSH est un refus d'ouverture d'un terminal SSH, avant tout flux.
type erreurSSH struct {
	code int
	cle  string
}

// chercherSSH lit la cible ssh:adresse du boîtier id pour u : boîtier
// visible (404), u agit sur son site (403), adresse déclarée (404),
// identifiant du coffre, s'il est donné, utilisable par u sur ce boîtier
// (404). Rien n'est ouvert ici ; secrets reste vide.
func chercherSSH(r *http.Request, d *app.Deps, u *app.Utilisateur, id int64, adresse, identifiant string) (Cible, *erreurSSH, error) {
	ctx := r.Context()
	introuvable := &erreurSSH{http.StatusNotFound, "console.error.not_found"}
	a, err := netip.ParseAddr(adresse)
	if err != nil || a.Zone() != "" || a.String() != adresse {
		return Cible{}, &erreurSSH{http.StatusBadRequest, "console.error.bad_request"}, nil
	}
	var idIdentifiant int64
	if identifiant != "" {
		if idIdentifiant, err = strconv.ParseInt(identifiant, 10, 64); err != nil || idIdentifiant <= 0 {
			return Cible{}, &erreurSSH{http.StatusBadRequest, "console.error.bad_request"}, nil
		}
	}
	c := Cible{BoitierID: id, Type: "ssh", Port: "ssh:" + adresse}
	var site *int64
	var version string
	err = d.DB.QueryRowContext(ctx, `SELECT nom, site_id, IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`, id).Scan(&c.Boitier, &site, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Cible{}, introuvable, nil
	}
	if err != nil {
		return Cible{}, nil, err
	}
	if !auth.PeutVoirSite(u, site) {
		return Cible{}, introuvable, nil
	}
	if !auth.PeutAgir(u, site) || !u.Peut(droits.SSHDeclare) {
		return Cible{}, &erreurSSH{http.StatusForbidden, "console.ssh.forbidden"}, nil
	}
	ad, err := connexions.AdresseDeclaree(ctx, d, id, c.Port)
	if errors.Is(err, connexions.ErrInconnue) {
		return Cible{}, introuvable, nil
	}
	if err != nil {
		return Cible{}, nil, err
	}
	c.NomPort = ad.Nom
	c.agentAncien = agentproto.AgentSansConnexions(version)
	c.ssh = &paramSSH{adresse: netip.AddrPortFrom(ad.Adresse, uint16(ad.Port))}
	if idIdentifiant != 0 {
		opts, _ := identifiants.Choisir(ctx, d, u, id, "")
		i := slices.IndexFunc(opts, func(o formulaire.Option) bool { return o.Valeur == identifiant })
		if i < 0 {
			return Cible{}, introuvable, nil
		}
		c.ssh.identifiant = opts[i].Libelle
		c.ssh.idIdentifiant = idIdentifiant
	}
	return c, nil, nil
}

// ouvrirApercu lit l'utilisateur de l'identifiant choisi pour la cible
// ssh et les secrets qu'il porte, sans les desceller ni journaliser ; sans
// identifiant, rien.
func ouvrirApercu(ctx context.Context, d *app.Deps, c Cible) error {
	if c.ssh.idIdentifiant == 0 {
		return nil
	}
	a, err := identifiants.ApercuPour(ctx, d, c.BoitierID, "", c.ssh.idIdentifiant)
	if err != nil {
		return err
	}
	c.ssh.apercu = a
	return nil
}

// ouvrirSecrets descelle l'identifiant choisi (journal
// journal.credential_used, sans valeur), clé d'hôte vérifiée ; sans
// identifiant, rien.
func (f *fluxSSH) ouvrirSecrets(ctx context.Context) error {
	p := f.cible.ssh
	if p.idIdentifiant == 0 {
		return nil
	}
	s, err := identifiants.SecretsPour(ctx, f.d, f.ouvreur, f.cible.BoitierID, "", p.idIdentifiant, f.cible.Port)
	if err != nil {
		log.Printf("console: ssh %s (boîtier %d) : identifiant : %v", p.adresse, f.cible.BoitierID, err)
		f.coffreKO.Store(true)
		return errCoffre
	}
	p.secrets = s
	return nil
}

// detailSSH rend le détail du journal d'une session SSH : adresse et
// identifiant par son nom (ou « saisie à la main »).
func detailSSH(c Cible, langue string) string {
	nom := c.ssh.identifiant
	if nom == "" {
		nom = i18n.T(langue, "console.ssh.manual")
	}
	return fmt.Sprintf("%s · %s · %s", c.NomPort, c.ssh.adresse, nom)
}
