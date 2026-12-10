package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Technician session: HttpOnly cookie, SameSite=Strict, 30 min sliding,
// tied to the arrival interface.
const (
	nomCookieSession = "relais_session"
	dureeSession     = 30 * time.Minute
	// attenteBlocage is offered after "too many attempts": the first block
	// of milestone 2 lasts 30 s, then doubles.
	attenteBlocage = 30
)

type session struct {
	id     local.Identite
	iface  string
	expire time.Time
	cle    bool // opened by security key: depends on the key's presence
}

// Watching the security key: checked every pasCle; a session opened by
// key tolerates margeCle of lag on this check.
const (
	pasCle   = 2 * time.Second
	margeCle = 2 * pasCle
)

// sessions are the open sessions, in memory: an agent restart requires
// logging in again.
type sessions struct {
	mu         sync.Mutex
	m          map[string]*session
	maintenant func() time.Time
	// cleVue: last moment a security key was plugged in. delaiCle: time a
	// session opened by key holds after the key is removed (hub setting).
	cleVue   time.Time
	delaiCle func() time.Duration
}

// surveillerCle records, until the end of ctx, the moments a security key
// is plugged in, and closes the sessions opened by key whose key has been
// removed for longer than the delay.
func (s *sessions) surveillerCle(ctx context.Context, branchee func() bool) {
	tic := time.NewTicker(pasCle)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic.C:
		}
		s.regarderCle(branchee())
	}
}

func (s *sessions) regarderCle(branchee bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.maintenant()
	if branchee {
		s.cleVue = n
		return
	}
	for jeton, ss := range s.m {
		if ss.cle && s.cleRetiree(n) {
			delete(s.m, jeton)
		}
	}
}

// cleRetiree says whether the key has been removed for longer than the
// delay; mu held.
func (s *sessions) cleRetiree(n time.Time) bool {
	delai := time.Duration(0)
	if s.delaiCle != nil {
		delai = s.delaiCle()
	}
	return n.Sub(s.cleVue) > delai+margeCle
}

func nouvellesSessions() *sessions {
	return &sessions{m: map[string]*session{}, maintenant: time.Now}
}

// ouvrir opens a session for id, arrived through r's interface; cle: by
// security key, it closes again when the key is removed.
func (s *sessions) ouvrir(w http.ResponseWriter, r *http.Request, id local.Identite, cle bool) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	iface := interfaceDe(r.Context())
	s.mu.Lock()
	n := s.maintenant()
	if cle {
		s.cleVue = n
	}
	s.m[jeton] = &session{id: id, iface: iface, expire: n.Add(dureeSession), cle: cle}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: nomCookieSession, Value: jeton, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: iface == interfaceEth0,
	})
	return nil
}

// lire returns the identity of r's session, and extends it by 30 min.
func (s *sessions) lire(r *http.Request) (local.Identite, bool) {
	k, err := r.Cookie(nomCookieSession)
	if err != nil {
		return local.Identite{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss, ok := s.m[k.Value]
	if !ok {
		return local.Identite{}, false
	}
	n := s.maintenant()
	if !n.Before(ss.expire) || ss.cle && s.cleRetiree(n) {
		delete(s.m, k.Value)
		return local.Identite{}, false
	}
	if ss.iface != interfaceDe(r.Context()) {
		return local.Identite{}, false
	}
	ss.expire = n.Add(dureeSession)
	return ss.id, true
}

// fermer closes r's session and erases its cookie.
func (s *sessions) fermer(w http.ResponseWriter, r *http.Request) {
	if k, err := r.Cookie(nomCookieSession); err == nil {
		s.mu.Lock()
		delete(s.m, k.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: nomCookieSession, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

type cleIdentite struct{}

func avecIdentite(ctx context.Context, id local.Identite) context.Context {
	return context.WithValue(ctx, cleIdentite{}, id)
}

// identiteDe returns the technician of the request's session, for the
// technician pages.
func identiteDe(ctx context.Context) (local.Identite, bool) {
	id, ok := ctx.Value(cleIdentite{}).(local.Identite)
	return id, ok
}

// identiteOuClient returns the session's technician, or the identity of a
// client-mode action.
func identiteOuClient(r *http.Request) local.Identite {
	if id, ok := identiteDe(r.Context()); ok {
		return id
	}
	return local.Identite{Origine: "web"}
}

// versConnexion sends to login, then to the requested page.
func versConnexion(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/connexion?suite="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
}

// exigerTechnicien serves h only to requests with a session.
func (a *appli) exigerTechnicien(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := identiteDe(r.Context()); !ok {
			versConnexion(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// suiteSure keeps a continuation internal to the box, "/" otherwise.
func suiteSure(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") || strings.HasPrefix(s, "/connexion") {
		return "/"
	}
	return s
}

// donneesConnexion are those of the login page: the list of technicians,
// or the PIN of one of them.
type donneesConnexion struct {
	Techniciens []techConnexion
	Choisi      *techConnexion
	Suite       string
	Cle         bool // a security key is plugged into the box
}

type techConnexion struct{ Identifiant, Nom string }

func monterConnexion(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /connexion", a.pageConnexion)
	mux.HandleFunc("POST /connexion", a.entrer)
	mux.HandleFunc("POST /connexion/cle", a.entrerParCle)
	mux.HandleFunc("POST /deconnexion", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := identiteDe(r.Context()); ok {
			a.s.Journal(id, "web.sortie", "")
		}
		a.sessions.fermer(w, r)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
}

func (a *appli) techniciens() []techConnexion {
	var l []techConnexion
	for _, t := range a.s.Techniciens() {
		l = append(l, techConnexion{t.Identifiant, t.Nom})
	}
	return l
}

func (a *appli) pageConnexion(w http.ResponseWriter, r *http.Request) {
	if _, ok := identiteDe(r.Context()); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := donneesConnexion{Techniciens: a.techniciens(), Suite: suiteSure(r.URL.Query().Get("suite")), Cle: a.s.CleBranchee()}
	if choisi := r.URL.Query().Get("identifiant"); choisi != "" {
		for i := range d.Techniciens {
			if d.Techniciens[i].Identifiant == choisi {
				d.Choisi = &d.Techniciens[i]
			}
		}
	}
	a.afficher(w, r, "connexion", Page{Titre: "box.login.title", Donnees: d})
}

// entrer checks identifier and PIN. Every refusal has the same answer:
// the list of technicians and the same message, without repeating
// anything of the input.
func (a *appli) entrer(w http.ResponseWriter, r *http.Request) {
	suite := suiteSure(r.PostFormValue("suite"))
	source, _, _ := net.SplitHostPort(r.RemoteAddr)
	id, err := a.s.EntrerTechnicien(r.PostFormValue("identifiant"), r.PostFormValue("pin"), "web", source)
	if err == nil {
		if err := a.sessions.ouvrir(w, r, id, false); err != nil {
			log.Printf("page web : session : %v", err)
			http.Error(w, i18n.T(langueDe(r), "box.error.internal"), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, suite, http.StatusSeeOther)
		return
	}
	d := donneesConnexion{Techniciens: a.techniciens(), Suite: suite, Cle: a.s.CleBranchee()}
	p := Page{Titre: "box.login.title", Donnees: d, Erreur: true, Code: http.StatusForbidden}
	if errors.Is(err, agent.ErrTropDEssais) {
		p.Message = i18n.T(langueDe(r), "box.login.blocked", attenteBlocage)
		p.Rafraichir, p.Vers = attenteBlocage, "/connexion"
		p.Code = http.StatusTooManyRequests
	} else {
		if !errors.Is(err, local.ErrRefuse) {
			log.Printf("page web : connexion : %v", err)
		}
		p.Message = i18n.T(langueDe(r), "box.login.refused")
	}
	a.afficher(w, r, "connexion", p)
}

// entrerParCle opens a session for the technician whose security key is
// plugged into the box, once the key is touched. The session holds as
// long as the key is there, then the delay set on the hub.
func (a *appli) entrerParCle(w http.ResponseWriter, r *http.Request) {
	suite := suiteSure(r.PostFormValue("suite"))
	id, err := a.s.EntrerParCle(r.Context(), "web")
	if err == nil {
		if err := a.sessions.ouvrir(w, r, id, true); err != nil {
			log.Printf("page web : session : %v", err)
			http.Error(w, i18n.T(langueDe(r), "box.error.internal"), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, suite, http.StatusSeeOther)
		return
	}
	d := donneesConnexion{Techniciens: a.techniciens(), Suite: suite, Cle: a.s.CleBranchee()}
	p := Page{Titre: "box.login.title", Donnees: d, Erreur: true, Code: http.StatusForbidden}
	switch {
	case errors.Is(err, local.ErrRefuse):
		p.Message = i18n.T(langueDe(r), "box.login.key.refused")
	case errors.Is(err, agent.ErrCleAbsente):
		p.Message = i18n.T(langueDe(r), "box.login.key.absent")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, agent.ErrCleOccupee):
		p.Message = i18n.T(langueDe(r), "box.login.key.untouched")
	default:
		log.Printf("page web : clé de sécurité : %v", err)
		p.Message = i18n.T(langueDe(r), "box.login.key.error")
	}
	a.afficher(w, r, "connexion", p)
}
