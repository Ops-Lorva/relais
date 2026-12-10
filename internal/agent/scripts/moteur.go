package scripts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/lignes"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// ErrDemande: malformed start request (id, connection, destination).
var ErrDemande = errors.New("scripts : demande invalide")

// errExecuteurAbsent: the executor never introduced itself.
var errExecuteurAbsent = errors.New("exécuteur jamais présenté")

const (
	// dureeMaxPlafond bounds duree_max (and replaces it if missing).
	dureeMaxPlafond = 4 * time.Hour
	// delaiArret: SIGKILL after SIGTERM.
	delaiArret = 10 * time.Second
	// delaiLister bounds "--lister".
	delaiLister = 10 * time.Second
	// maxEvenements: steps and lines kept for Suivre; beyond it, the oldest
	// are forgotten.
	maxEvenements = 20000
	// gardeesFinies: finished executions kept for Suivre.
	gardeesFinies = 50
	// abandonSuivi: a follower that no longer reads is abandoned.
	abandonSuivi = time.Minute
)

var (
	motifConnexion = regexp.MustCompile(`^(console:[A-Za-z0-9._-]{1,64}|(ssh|telnet):[A-Za-z0-9.:%\[\]_-]{1,253})$`)
	motifParam     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	motifSecret    = regexp.MustCompile(`^RELAIS_[A-Z0-9_]{1,96}$`)
	// reservees: variables set by the agent, never by a secret.
	reservees = []string{EnvExecution, EnvConnexion, EnvConsole, EnvDestination, EnvSocket, EnvJeton, EnvAide, EnvAidePython}
)

type moteur struct {
	ctx         context.Context
	dossier     string
	conf        *confiance
	g           *magasin
	hist        *historique
	lues        *lectures // last inventory read per connection
	l           lanceur
	envoyer     func(agentproto.Message) error
	maintenant  func() time.Time
	socket      string // Composants.Socket, given to the scripts
	dossierAide string
	// Replaced in tests.
	delaiArret, delaiLister time.Duration

	mu          sync.Mutex
	telecharger func(context.Context, agentproto.ScriptPublie) ([]byte, error)
	aide        *aide.Service // scripts' drops; nil in tests
	// fenetres: held TFTP drops, concluded at the end (Composants.Fenetres).
	fenetres   *fenetres.Fenetres
	executions map[string]*execution
	finies     []string
	connexions map[string]string // connection → execution id
	enCours    sync.WaitGroup
	listeMu    sync.Mutex // one received list at a time
}

var _ Moteur = (*moteur)(nil)

func nouveauMoteur(ctx context.Context, c Composants, l lanceur) (*moteur, error) {
	conf, err := chargerConfiance(c.Dossier)
	if err != nil {
		return nil, err
	}
	hist, err := chargerHistorique(c.Dossier)
	if err != nil {
		return nil, err
	}
	envoyer := c.Envoyer
	if envoyer == nil {
		envoyer = func(agentproto.Message) error { return nil }
	}
	socket, dossierAide := c.Socket, c.Aide
	if socket == "" {
		socket = CheminSocket
	}
	if dossierAide == "" {
		dossierAide = DossierAide
	}
	m := &moteur{
		socket: socket, dossierAide: dossierAide,
		ctx: ctx, dossier: c.Dossier, conf: conf, g: &magasin{dossier: c.Dossier, conf: conf}, hist: hist, lues: chargerLectures(c.Dossier), l: l,
		envoyer: envoyer, maintenant: time.Now, delaiArret: delaiArret, delaiLister: delaiLister, fenetres: c.Fenetres,
		executions: map[string]*execution{}, connexions: map[string]string{},
	}
	go func() {
		<-ctx.Done()
		m.mu.Lock()
		var l []*execution
		for _, x := range m.executions {
			l = append(l, x)
		}
		m.mu.Unlock()
		for _, x := range l {
			m.arreter(x, agentproto.CodeInterrompu)
		}
	}()
	return m, nil
}

// attendreTout waits for the end of the executions in progress.
func (m *moteur) attendreTout() { m.enCours.Wait() }

// evenement is a step or a line of an execution.
type evenement struct {
	etape *agentproto.ExecutionEtat
	ligne string
}

// execution is an execution in progress or finished. Neither secret nor
// token is kept in it: only the mask (in the launcher's splitters) knows
// them, for the duration of the execution.
type execution struct {
	id     string
	d      Demande // without Secrets
	script Script
	debut  time.Time

	mu             sync.Mutex
	change         chan struct{} // closed, then replaced, at each event
	evts           []evenement
	base           int // forgotten events
	etapes         []agentproto.ExecutionEtat
	dernieres      []string
	derniereErreur string
	fin            *agentproto.ExecutionFin
	p              processus
	arret          int
	minuteurs      []*time.Timer
	// donnees: structured lines (lignes.ParExecutionMax at most), removed
	// from the readable output; ignorees: malformed or in excess.
	donnees  []lignes.Ligne
	ignorees int
}

func (x *execution) ajouter(ev evenement) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.evts = append(x.evts, ev)
	if len(x.evts) > maxEvenements+maxEvenements/4 {
		n := len(x.evts) - maxEvenements
		x.evts = append([]evenement(nil), x.evts[n:]...)
		x.base += n
	}
	if ev.etape != nil {
		x.etapes = append(x.etapes, *ev.etape)
	} else {
		x.dernieres = append(x.dernieres, ev.ligne)
		if len(x.dernieres) > 2*lignesHistorique {
			x.dernieres = append([]string(nil), x.dernieres[len(x.dernieres)-lignesHistorique:]...)
		}
	}
	close(x.change)
	x.change = make(chan struct{})
}

func (x *execution) ligneSortie(l string) {
	if e, ok := lireEtape(l, len(x.script.Manifeste.Etapes)); ok {
		e.ID = x.id
		x.ajouter(evenement{etape: &e})
		return
	}
	if lignes.EstDonnee(l) {
		x.donnee(l)
		return
	}
	x.ajouter(evenement{ligne: l})
}

// donnee keeps a structured line of the standard output (already
// masked), or counts it if it is malformed or in excess.
func (x *execution) donnee(l string) {
	d, ok := lignes.Analyser(l)
	x.mu.Lock()
	defer x.mu.Unlock()
	if !ok || len(x.donnees) >= lignes.ParExecutionMax {
		x.ignorees++
		return
	}
	x.donnees = append(x.donnees, d)
}

// parties splits the structured lines of execution id into
// execution.donnees messages of agentproto.DonneesOctetsMax at most (JSON
// of the lines; a single line always goes through); none without a line
// or an ignored one.
func parties(id string, donnees []lignes.Ligne, ignorees int) []agentproto.ExecutionDonnees {
	if len(donnees) == 0 && ignorees == 0 {
		return nil
	}
	var l []agentproto.ExecutionDonnees
	p := agentproto.ExecutionDonnees{ID: id, Partie: 1, Lignes: []lignes.Ligne{}}
	taille := 0
	for _, d := range donnees {
		b, _ := json.Marshal(d)
		if len(p.Lignes) > 0 && taille+len(b) > agentproto.DonneesOctetsMax {
			l = append(l, p)
			p = agentproto.ExecutionDonnees{ID: id, Partie: p.Partie + 1}
			taille = 0
		}
		p.Lignes = append(p.Lignes, d)
		taille += len(b) + 1
	}
	p.Derniere, p.Ignorees = true, ignorees
	return append(l, p)
}

func (x *execution) ligneErreur(l string) {
	x.ajouter(evenement{ligne: l})
	if strings.TrimSpace(l) != "" {
		x.mu.Lock()
		x.derniereErreur = l
		x.mu.Unlock()
	}
}

func idAleatoire(prefixe string) string {
	var b [6]byte
	rand.Read(b[:])
	return prefixe + hex.EncodeToString(b[:])
}

// trouver returns the script of a request: local, or signed (downloaded
// on demand for the hub, decision 6). Outside the hub, a signed script
// must be published to this box.
func (m *moteur) trouver(ctx context.Context, d Demande) (entree, error) {
	if d.Local {
		return m.g.local(d.Slug, d.Version)
	}
	e, err := m.g.publie(d.Slug, d.Version)
	if errors.Is(err, ErrInconnu) && duHub(d.Origine) && d.Script != nil && d.Script.Slug == d.Slug && d.Script.Version == d.Version {
		m.mu.Lock()
		telecharger := m.telecharger
		m.mu.Unlock()
		if telecharger == nil {
			return entree{}, err
		}
		b, err := telecharger(ctx, *d.Script)
		if err != nil {
			return entree{}, err
		}
		if err := m.g.ajouterPublie(*d.Script, b); err != nil {
			return entree{}, err
		}
		return m.g.publie(d.Slug, d.Version)
	}
	if err == nil && !duHub(d.Origine) && !m.g.visible(d.Slug, d.Version) {
		return entree{}, ErrInconnu
	}
	return e, err
}

// environnement returns the script's environment (docs/en/scripts.md)
// and the values to mask.
func (m *moteur) environnement(d Demande, jeton string) ([]string, []string) {
	env := map[string]string{}
	for k, v := range d.Params {
		if motifParam.MatchString(k) && !strings.ContainsRune(v, 0) {
			env[agentproto.VariableParam(k)] = v
		}
	}
	secrets := []string{jeton}
	for k, v := range d.Secrets {
		if motifSecret.MatchString(k) && !slices.Contains(reservees, k) && !strings.ContainsRune(v, 0) {
			env[k] = v
			secrets = append(secrets, v)
		}
	}
	console, _ := strings.CutPrefix(d.Connexion, "console:")
	if console == d.Connexion {
		console = ""
	}
	for k, v := range map[string]string{
		EnvExecution: d.ID, EnvConnexion: d.Connexion, EnvConsole: console, EnvDestination: d.Destination,
		EnvSocket: m.socket, EnvJeton: jeton,
	} {
		env[k] = v
	}
	for k, v := range environnementBase(m.dossierAide) {
		env[k] = v
	}
	l := make([]string, 0, len(env))
	for k, v := range env {
		l = append(l, k+"="+v)
	}
	sort.Strings(l)
	return l, secrets
}

// environnementBase: helper library (PATH, PYTHONPATH), language.
func environnementBase(aide string) map[string]string {
	return map[string]string{
		EnvAide: aide + "/relais.sh", EnvAidePython: aide + "/relais.py",
		"PATH": aide + ":/usr/bin:/bin", "PYTHONPATH": aide, "LANG": "C.UTF-8",
	}
}

func dureeMax(s Script) time.Duration {
	d, err := time.ParseDuration(s.Manifeste.DureeMax)
	if err != nil || d <= 0 || d > dureeMaxPlafond {
		return dureeMaxPlafond
	}
	return d
}

func besoinReseau(s Script) bool { return slices.Contains(s.Manifeste.Besoin, "reseau") }

func (m *moteur) Lister(technicien bool) []Script { return m.g.lister(technicien) }

func (m *moteur) Lancer(ctx context.Context, d Demande) (string, error) {
	if m.ctx.Err() != nil {
		return "", ErrIndisponible
	}
	if d.ID == "" {
		d.ID = idAleatoire("l-")
	}
	if !agentproto.IDExecutionValide(d.ID) {
		return "", fmt.Errorf("%w : id %q", ErrDemande, d.ID)
	}
	if d.Connexion != "" && !motifConnexion.MatchString(d.Connexion) {
		return "", fmt.Errorf("%w : connexion %q", ErrDemande, d.Connexion)
	}
	if _, err := agentproto.LireDestination(d.Destination); err != nil {
		return "", fmt.Errorf("%w : destination %q", ErrDemande, d.Destination)
	}
	e, err := m.trouver(ctx, d)
	if err != nil {
		return "", err
	}
	if !d.Technicien && !permisClient(e.Script) {
		return "", ErrRefuse
	}
	jeton := jetonAleatoire()
	env, secrets := m.environnement(d, jeton)
	d.Secrets = nil
	x := &execution{id: d.ID, d: d, script: e.Script, debut: m.maintenant(), change: make(chan struct{})}

	m.mu.Lock()
	if m.executions[d.ID] != nil {
		m.mu.Unlock()
		return "", fmt.Errorf("%w : exécution %s déjà lancée", ErrOccupe, d.ID)
	}
	if d.Connexion != "" && m.connexions[d.Connexion] != "" {
		m.mu.Unlock()
		return "", ErrOccupe
	}
	m.executions[d.ID] = x
	if d.Connexion != "" {
		m.connexions[d.Connexion] = d.ID
	}
	m.enCours.Add(1)
	m.mu.Unlock()

	masque := nouveauMasque(secrets)
	so, se := nouveauDecoupeur(masque, x.ligneSortie), nouveauDecoupeur(masque, x.ligneErreur)
	var muSo, muSe sync.Mutex
	sortie := func(f int, b []byte) {
		if f == fluxSortie {
			muSo.Lock()
			so.ecrire(b)
			muSo.Unlock()
		} else {
			muSe.Lock()
			se.ecrire(b)
			muSe.Unlock()
		}
	}
	desc := description{ID: d.ID, Zip: e.zip, Racine: e.racine, Executable: e.Script.Manifeste.Executable, Env: env,
		Connexion: d.Connexion, Destination: d.Destination, UtilisateurID: d.UtilisateurID}
	p, err := m.l.demarrer(desc, jeton, besoinReseau(e.Script), sortie)
	if err != nil {
		m.mu.Lock()
		delete(m.executions, d.ID)
		if d.Connexion != "" {
			delete(m.connexions, d.Connexion)
		}
		m.mu.Unlock()
		m.enCours.Done()
		return "", fmt.Errorf("scripts : lancement de %s : %w", d.Slug, err)
	}
	x.mu.Lock()
	x.p = p
	x.minuteurs = append(x.minuteurs, time.AfterFunc(dureeMax(e.Script), func() { m.arreter(x, agentproto.CodeDureeMax) }))
	x.mu.Unlock()
	if m.ctx.Err() != nil {
		m.arreter(x, agentproto.CodeInterrompu)
	}
	go func() {
		defer m.enCours.Done()
		code, err := p.attendre()
		muSo.Lock()
		so.fermer()
		muSo.Unlock()
		muSe.Lock()
		se.fermer()
		muSe.Unlock()
		m.finir(x, masque, code, err)
	}()
	return d.ID, nil
}

// finir closes x: code, history, report of a local execution.
func (m *moteur) finir(x *execution, masque *masque, code int, err error) {
	x.mu.Lock()
	switch {
	case x.arret != 0:
		code = x.arret
	case errors.Is(err, errExecuteurAbsent):
		code = agentproto.CodeLancement
	case err != nil:
		log.Printf("scripts : exécution %s : %v", x.id, err)
		code = agentproto.CodeInterrompu
	}
	for _, t := range x.minuteurs {
		t.Stop()
	}
	// Held TFTP drops: kept if the execution succeeds, except an intruder
	// (drop without a known address coming from an address other than those
	// the script announced), which makes it fail.
	if intrus := m.fenetres.Conclure(x.id, code == 0); intrus.IsValid() && code == 0 {
		code = agentproto.CodeDepotRefuse
		x.derniereErreur = fmt.Sprintf("%v : %s", ErrDepotIntrus, intrus)
	}
	fin := agentproto.ExecutionFin{ID: x.id, Code: code, DerniereErreur: x.derniereErreur, Debut: x.debut.Unix(), Fin: m.maintenant().Unix()}
	params := map[string]string{}
	for k, v := range x.d.Params {
		if motifParam.MatchString(k) {
			params[k] = masque.remplacer(v)
		}
	}
	lignes := x.dernieres
	if len(lignes) > lignesHistorique {
		lignes = lignes[len(lignes)-lignesHistorique:]
	}
	locale := agentproto.ExecutionLocale{
		ID: x.id, Slug: x.script.Slug, Version: x.script.Version, Local: x.script.Local, UtilisateurID: x.d.UtilisateurID,
		Technicien: x.d.Identifiant, Origine: x.d.Origine, Params: params, Connexion: x.d.Connexion, Destination: x.d.Destination,
		Etapes: dernieresEtapes(x.etapes), Lignes: append([]string(nil), lignes...), Debut: fin.Debut, Fin: fin.Fin, Code: code,
		DerniereErreur: fin.DerniereErreur,
	}
	donnees := parties(x.id, x.donnees, x.ignorees)
	lues := x.donnees
	x.donnees = nil
	x.mu.Unlock()

	// Inventory: its read stays offered to the local forms.
	if x.script.Manifeste.ARole(manifeste.RoleInventaire) {
		if err := m.lues.noter(x.d.Connexion, time.Unix(fin.Fin, 0), lues); err != nil {
			log.Printf("scripts : lecture de %s : %v", x.id, err)
		}
	}

	// Structured lines first, through the offline queue: the hub has them
	// before execution.fin or execution.locale.
	for _, p := range donnees {
		if msg, err := agentproto.Nouveau(agentproto.TExecutionDonnees, p); err == nil {
			if err := m.envoyer(msg); err != nil {
				log.Printf("scripts : execution.donnees %s : %v", x.id, err)
			}
		}
	}

	// History and report before the visible end: whoever follows the
	// execution already finds it in the history.
	if err := m.hist.ajouter(locale); err != nil {
		log.Printf("scripts : historique : %v", err)
	}
	if !duHub(x.d.Origine) {
		if msg, err := agentproto.Nouveau(agentproto.TExecutionLocale, locale); err == nil {
			if err := m.envoyer(msg); err != nil {
				log.Printf("scripts : execution.locale %s : %v", x.id, err)
			}
		}
	}

	x.mu.Lock()
	x.fin = &fin
	x.p = nil
	close(x.change)
	x.change = make(chan struct{})
	x.mu.Unlock()

	m.mu.Lock()
	if x.d.Connexion != "" && m.connexions[x.d.Connexion] == x.id {
		delete(m.connexions, x.d.Connexion)
	}
	m.finies = append(m.finies, x.id)
	if len(m.finies) > gardeesFinies {
		delete(m.executions, m.finies[0])
		m.finies = m.finies[1:]
	}
	m.mu.Unlock()
}

// arreter requests the stop of x (SIGTERM, then SIGKILL after
// delaiArret); code is the end's code if no stop was already requested.
func (m *moteur) arreter(x *execution, code int) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.fin != nil || x.p == nil {
		return false
	}
	if x.arret == 0 {
		x.arret = code
	}
	p := x.p
	go p.arreter(false)
	x.minuteurs = append(x.minuteurs, time.AfterFunc(m.delaiArret, func() { p.arreter(true) }))
	return true
}

func (m *moteur) chercher(id string) *execution {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.executions[id]
}

func (m *moteur) Annuler(id string) error {
	x := m.chercher(id)
	if x == nil || !m.arreter(x, agentproto.CodeAnnulee) {
		return ErrInconnu
	}
	return nil
}

func (m *moteur) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	x := m.chercher(id)
	if x == nil {
		return nil, nil, nil, ErrInconnu
	}
	etapes, lignes := make(chan agentproto.ExecutionEtat), make(chan string)
	go func() {
		defer close(lignes)
		defer close(etapes)
		abandon := time.NewTimer(abandonSuivi)
		defer abandon.Stop()
		for i := 0; ; {
			x.mu.Lock()
			i = max(i, x.base)
			if i < x.base+len(x.evts) {
				ev := x.evts[i-x.base]
				x.mu.Unlock()
				i++
				abandon.Reset(abandonSuivi)
				if ev.etape != nil {
					select {
					case etapes <- *ev.etape:
					case <-abandon.C:
						return
					}
				} else {
					select {
					case lignes <- ev.ligne:
					case <-abandon.C:
						return
					}
				}
				continue
			}
			if x.fin != nil {
				x.mu.Unlock()
				return
			}
			change := x.change
			x.mu.Unlock()
			<-change
		}
	}()
	fin := func() agentproto.ExecutionFin {
		x.mu.Lock()
		defer x.mu.Unlock()
		if x.fin == nil {
			return agentproto.ExecutionFin{ID: id}
		}
		return *x.fin
	}
	return etapes, lignes, fin, nil
}

func (m *moteur) Historique() []agentproto.ExecutionLocale { return m.hist.liste() }

// Valeurs runs "--lister champ" without parameters or secrets, delaiLister
// at most; one JSON value (string or object) per line.
func (m *moteur) Valeurs(ctx context.Context, slug, version, champ string) ([]json.RawMessage, error) {
	e, err := m.g.publie(slug, version)
	if errors.Is(err, ErrInconnu) {
		e, err = m.g.local(slug, version)
	}
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(e.Script.Manifeste.Parametres, func(p manifeste.Parametre) bool { return p.ID == champ && p.Source == "script" }) {
		return nil, fmt.Errorf("%w : champ %q sans source script", ErrInconnu, champ)
	}
	id, jeton := idAleatoire("v-"), jetonAleatoire()
	env := []string{EnvExecution + "=" + id}
	for k, v := range environnementBase(m.dossierAide) {
		env = append(env, k+"="+v)
	}
	sort.Strings(env)
	var mu sync.Mutex
	var lignes []string
	derniere := ""
	masque := nouveauMasque([]string{jeton})
	so := nouveauDecoupeur(masque, func(l string) { lignes = append(lignes, l) })
	se := nouveauDecoupeur(masque, func(l string) {
		if strings.TrimSpace(l) != "" {
			derniere = l
		}
	})
	desc := description{ID: id, Zip: e.zip, Racine: e.racine, Executable: e.Script.Manifeste.Executable, Args: []string{"--lister", champ}, Env: env}
	p, err := m.l.demarrer(desc, jeton, besoinReseau(e.Script), func(f int, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		if f == fluxSortie {
			so.ecrire(b)
		} else {
			se.ecrire(b)
		}
	})
	if err != nil {
		return nil, err
	}
	var depasse sync.Once
	trop := false
	tuer := func() { depasse.Do(func() { trop = true; p.arreter(true) }) }
	t := time.AfterFunc(m.delaiLister, tuer)
	fini := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			tuer()
		case <-fini:
		}
	}()
	code, err := p.attendre()
	close(fini)
	t.Stop()
	depasse.Do(func() {})
	mu.Lock()
	defer mu.Unlock()
	so.fermer()
	se.fermer()
	switch {
	case trop:
		return nil, fmt.Errorf("--lister %s : pas de réponse en %v", champ, m.delaiLister)
	case err != nil:
		return nil, err
	case code != 0:
		return nil, fmt.Errorf("--lister %s : code %d : %s", champ, code, derniere)
	}
	valeurs := []json.RawMessage{}
	for i, l := range lignes {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if !json.Valid([]byte(l)) || (l[0] != '"' && l[0] != '{') {
			return nil, fmt.Errorf("--lister %s : ligne %d illisible", champ, i+1)
		}
		valeurs = append(valeurs, json.RawMessage(l))
	}
	return valeurs, nil
}

func (m *moteur) DeposerLocal(identifiant string, zip io.Reader) (Script, error) {
	return m.g.deposerLocal(identifiant, zip)
}

func (m *moteur) ClesEnAttente() []Cle { return m.conf.attente() }

// AccepterCle makes a pending key trusted and tells the hub.
func (m *moteur) AccepterCle(identifiant, empreinte string) error {
	if err := m.conf.accepter(identifiant, empreinte); err != nil {
		return err
	}
	if msg, err := agentproto.Nouveau(agentproto.TConfianceEtat, agentproto.ConfianceEtat{Cles: m.conf.cles()}); err == nil {
		m.envoyer(msg)
	}
	return nil
}
