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

// Session technicien : cookie HttpOnly, SameSite=Strict, 30 min
// glissantes, liée à l'interface d'arrivée.
const (
	nomCookieSession = "relais_session"
	dureeSession     = 30 * time.Minute
	// attenteBlocage est proposée après « trop d'essais » : le premier
	// blocage du jalon 2 dure 30 s, puis double.
	attenteBlocage = 30
)

type session struct {
	id     local.Identite
	iface  string
	expire time.Time
}

// sessions sont les sessions ouvertes, en mémoire : un redémarrage de
// l'agent demande de se reconnecter.
type sessions struct {
	mu         sync.Mutex
	m          map[string]*session
	maintenant func() time.Time
}

func nouvellesSessions() *sessions {
	return &sessions{m: map[string]*session{}, maintenant: time.Now}
}

// ouvrir ouvre une session pour id, arrivée par l'interface de r.
func (s *sessions) ouvrir(w http.ResponseWriter, r *http.Request, id local.Identite) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	iface := interfaceDe(r.Context())
	s.mu.Lock()
	s.m[jeton] = &session{id: id, iface: iface, expire: s.maintenant().Add(dureeSession)}
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: nomCookieSession, Value: jeton, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: iface == interfaceEth0,
	})
	return nil
}

// lire rend l'identité de la session de r, et la prolonge de 30 min.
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
	if !n.Before(ss.expire) {
		delete(s.m, k.Value)
		return local.Identite{}, false
	}
	if ss.iface != interfaceDe(r.Context()) {
		return local.Identite{}, false
	}
	ss.expire = n.Add(dureeSession)
	return ss.id, true
}

// fermer ferme la session de r et efface son cookie.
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

// identiteDe rend le technicien de la session de la requête, pour les
// pages technicien.
func identiteDe(ctx context.Context) (local.Identite, bool) {
	id, ok := ctx.Value(cleIdentite{}).(local.Identite)
	return id, ok
}

// identiteOuClient rend le technicien de la session, ou l'identité d'une
// action du mode client.
func identiteOuClient(r *http.Request) local.Identite {
	if id, ok := identiteDe(r.Context()); ok {
		return id
	}
	return local.Identite{Origine: "web"}
}

// versConnexion renvoie à la connexion, puis à la page demandée.
func versConnexion(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/connexion?suite="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
}

// exigerTechnicien sert h aux seules requêtes avec une session.
func (a *appli) exigerTechnicien(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := identiteDe(r.Context()); !ok {
			versConnexion(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// suiteSure garde une suite interne au boîtier, « / » sinon.
func suiteSure(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") || strings.HasPrefix(s, "/connexion") {
		return "/"
	}
	return s
}

// donneesConnexion sont celles de la page de connexion : la liste des
// techniciens, ou le PIN de l'un d'eux.
type donneesConnexion struct {
	Techniciens []techConnexion
	Choisi      *techConnexion
	Suite       string
}

type techConnexion struct{ Identifiant, Nom string }

func monterConnexion(mux *http.ServeMux, a *appli) {
	mux.HandleFunc("GET /connexion", a.pageConnexion)
	mux.HandleFunc("POST /connexion", a.entrer)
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
	d := donneesConnexion{Techniciens: a.techniciens(), Suite: suiteSure(r.URL.Query().Get("suite"))}
	if choisi := r.URL.Query().Get("identifiant"); choisi != "" {
		for i := range d.Techniciens {
			if d.Techniciens[i].Identifiant == choisi {
				d.Choisi = &d.Techniciens[i]
			}
		}
	}
	a.afficher(w, r, "connexion", Page{Titre: "box.login.title", Donnees: d})
}

// entrer vérifie identifiant et PIN. Tout refus a la même réponse : la
// liste des techniciens et le même message, sans rien répéter de la
// saisie.
func (a *appli) entrer(w http.ResponseWriter, r *http.Request) {
	suite := suiteSure(r.PostFormValue("suite"))
	source, _, _ := net.SplitHostPort(r.RemoteAddr)
	id, err := a.s.EntrerTechnicien(r.PostFormValue("identifiant"), r.PostFormValue("pin"), "web", source)
	if err == nil {
		if err := a.sessions.ouvrir(w, r, id); err != nil {
			log.Printf("page web : session : %v", err)
			http.Error(w, i18n.T(langueDe(r), "box.error.internal"), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, suite, http.StatusSeeOther)
		return
	}
	d := donneesConnexion{Techniciens: a.techniciens(), Suite: suite}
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
