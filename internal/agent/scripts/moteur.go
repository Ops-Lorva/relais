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

// ErrDemande : demande de lancement mal formée (id, connexion,
// destination).
var ErrDemande = errors.New("scripts : demande invalide")

// errExecuteurAbsent : l'exécuteur ne s'est jamais présenté.
var errExecuteurAbsent = errors.New("exécuteur jamais présenté")

const (
	// dureeMaxPlafond borne duree_max (et la remplace si absente).
	dureeMaxPlafond = 4 * time.Hour
	// delaiArret : SIGKILL après SIGTERM.
	delaiArret = 10 * time.Second
	// delaiLister borne « --lister ».
	delaiLister = 10 * time.Second
	// maxEvenements : étapes et lignes gardées pour Suivre ; au-delà, les
	// plus anciennes sont oubliées.
	maxEvenements = 20000
	// gardeesFinies : exécutions finies gardées pour Suivre.
	gardeesFinies = 50
	// abandonSuivi : un suivi qui ne lit plus est abandonné.
	abandonSuivi = time.Minute
)

var (
	motifConnexion = regexp.MustCompile(`^(console:[A-Za-z0-9._-]{1,64}|(ssh|telnet):[A-Za-z0-9.:%\[\]_-]{1,253})$`)
	motifParam     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	motifSecret    = regexp.MustCompile(`^RELAIS_[A-Z0-9_]{1,96}$`)
	// reservees : variables posées par l'agent, jamais par un secret.
	reservees = []string{EnvExecution, EnvConnexion, EnvConsole, EnvDestination, EnvSocket, EnvJeton, EnvAide, EnvAidePython}
)

type moteur struct {
	ctx         context.Context
	dossier     string
	conf        *confiance
	g           *magasin
	hist        *historique
	lues        *lectures // dernière lecture d'inventaire par connexion
	l           lanceur
	envoyer     func(agentproto.Message) error
	maintenant  func() time.Time
	socket      string // Composants.Socket, donnée aux scripts
	dossierAide string
	// Remplacés en test.
	delaiArret, delaiLister time.Duration

	mu          sync.Mutex
	telecharger func(context.Context, agentproto.ScriptPublie) ([]byte, error)
	aide        *aide.Service // dépôts des scripts ; nil en test
	// fenetres : dépôts TFTP retenus, conclus à la fin (Composants.Fenetres).
	fenetres   *fenetres.Fenetres
	executions map[string]*execution
	finies     []string
	connexions map[string]string // connexion → id de l'exécution
	enCours    sync.WaitGroup
	listeMu    sync.Mutex // une liste reçue à la fois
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

// attendreTout attend la fin des exécutions en cours.
func (m *moteur) attendreTout() { m.enCours.Wait() }

// evenement est une étape ou une ligne d'une exécution.
type evenement struct {
	etape *agentproto.ExecutionEtat
	ligne string
}

// execution est une exécution en cours ou finie. Ni secret ni jeton n'y
// sont gardés : seul le masque (dans les découpeurs du lanceur) les
// connaît, le temps de l'exécution.
type execution struct {
	id     string
	d      Demande // sans Secrets
	script Script
	debut  time.Time

	mu             sync.Mutex
	change         chan struct{} // fermé, puis remplacé, à chaque événement
	evts           []evenement
	base           int // événements oubliés
	etapes         []agentproto.ExecutionEtat
	dernieres      []string
	derniereErreur string
	fin            *agentproto.ExecutionFin
	p              processus
	arret          int
	minuteurs      []*time.Timer
	// donnees : lignes structurées (lignes.ParExecutionMax au plus),
	// retirées de la sortie lisible ; ignorees : mal formées ou en trop.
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

// donnee garde une ligne structurée de la sortie standard (déjà masquée),
// ou la compte si elle est mal formée ou en trop.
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

// parties découpe les lignes structurées de l'exécution id en messages
// execution.donnees de agentproto.DonneesOctetsMax au plus (JSON des
// lignes ; une ligne seule passe toujours) ; aucun sans ligne ni ignorée.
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

// trouver rend le script d'une demande : local, ou signé (téléchargé à la
// demande pour le hub, décision 6). Hors du hub, un script signé doit être
// publié vers ce boîtier.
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

// environnement rend l'environnement du script (docs/en/scripts.md) et les
// valeurs à masquer.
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

// environnementBase : bibliothèque d'aide (PATH, PYTHONPATH), langue.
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

// finir clôt x : code, historique, remontée d'une exécution locale.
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
	// Dépôts TFTP retenus : gardés si l'exécution réussit, sauf intrus
	// (dépôt sans adresse connue venu d'une autre adresse que celles que
	// le script a annoncées), qui la fait échouer.
	if intrus := m.fenetres.Conclure(x.id, code == 0); intrus.IsValid() && code == 0 {
		code = agentproto.CodeDepotRefuse
		x.derniereErreur = fmt.Sprintf("TFTP upload from %s, which is not the device: nothing was filed", intrus)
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

	// Inventaire : sa lecture reste proposée aux formulaires locaux.
	if x.script.Manifeste.ARole(manifeste.RoleInventaire) {
		if err := m.lues.noter(x.d.Connexion, time.Unix(fin.Fin, 0), lues); err != nil {
			log.Printf("scripts : lecture de %s : %v", x.id, err)
		}
	}

	// Lignes structurées d'abord, par la file hors ligne : le hub les a
	// avant execution.fin ou execution.locale.
	for _, p := range donnees {
		if msg, err := agentproto.Nouveau(agentproto.TExecutionDonnees, p); err == nil {
			if err := m.envoyer(msg); err != nil {
				log.Printf("scripts : execution.donnees %s : %v", x.id, err)
			}
		}
	}

	// Historique et remontée avant la fin visible : qui suit l'exécution
	// la retrouve déjà dans l'historique.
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

// arreter demande l'arrêt de x (SIGTERM, puis SIGKILL après delaiArret) ;
// code est celui de la fin si aucun arrêt n'était déjà demandé.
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

// Valeurs exécute « --lister champ » sans paramètre ni secret, delaiLister
// au plus ; une valeur JSON (chaîne ou objet) par ligne.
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

// AccepterCle rend de confiance une clé en attente et le dit au hub.
func (m *moteur) AccepterCle(identifiant, empreinte string) error {
	if err := m.conf.accepter(identifiant, empreinte); err != nil {
		return err
	}
	if msg, err := agentproto.Nouveau(agentproto.TConfianceEtat, agentproto.ConfianceEtat{Cles: m.conf.cles()}); err == nil {
		m.envoyer(msg)
	}
	return nil
}
