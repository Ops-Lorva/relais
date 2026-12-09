package web

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

// Ports de la page, remplacés en test.
var (
	adresseHTTP  = ":80"
	adresseHTTPS = ":443"
)

// Interfaces d'arrivée d'une requête.
const (
	interfaceWifi = "wifi" // Wi‑Fi de gestion, en HTTP
	interfaceEth0 = "eth0" // réseau du client, en HTTPS et en mode technicien
)

// webReseauClient est la valeur du réglage web_reseau_client qui ouvre la
// page sur eth0 ; toute autre valeur (non, vide) la ferme.
const webReseauClient = "technicien"

// csp : aucun script en ligne, aucune page dans un cadre.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"frame-ancestors 'none'; form-action 'self'; base-uri 'none'"

type cleInterface struct{}

func avecInterface(ctx context.Context, iface string) context.Context {
	return context.WithValue(ctx, cleInterface{}, iface)
}

// interfaceDe rend l'interface d'arrivée ; sans elle, le Wi‑Fi.
func interfaceDe(ctx context.Context) string {
	if i, ok := ctx.Value(cleInterface{}).(string); ok {
		return i
	}
	return interfaceWifi
}

// Servir sert la page jusqu'à la fin de ctx : :80 sur les adresses wifi()
// (Wi‑Fi de gestion), :443 en HTTPS et :80 redirigé sur les adresses
// eth0(), selon le réglage web_reseau_client. Les adresses sont relues à
// chaque requête ; sans certificat (web/cert.pem), eth0 n'est pas servi.
func Servir(ctx context.Context, s local.Service, dossier string, wifi, eth0 func() []netip.Addr) error {
	a := nouvelleAppli(s, dossier)
	go a.sessions.surveillerCle(ctx, s.CleBranchee)
	h := a.gestionnaire()
	serveurs := []*http.Server{
		{Addr: adresseHTTP, Handler: a.aiguillerHTTP(h, wifi, eth0)},
		{Addr: adresseHTTPS, Handler: a.aiguillerHTTPS(h, eth0), TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, GetCertificate: a.cert.charger(dossier),
		}},
	}
	erreurs := make(chan error, len(serveurs))
	for _, srv := range serveurs {
		srv.ReadHeaderTimeout = 10 * time.Second
		srv.IdleTimeout = 2 * time.Minute
		srv.BaseContext = func(net.Listener) context.Context { return ctx }
		go func() {
			var err error
			if srv.TLSConfig != nil {
				err = srv.ListenAndServeTLS("", "")
			} else {
				err = srv.ListenAndServe()
			}
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			erreurs <- err
		}()
	}
	// Un port pris n'arrête pas l'autre : le service journalise l'erreur
	// quand tous sont tombés.
	var errs []error
	for len(errs) < len(serveurs) {
		select {
		case <-ctx.Done():
			fin, annuler := context.WithTimeout(context.Background(), 5*time.Second)
			defer annuler()
			for _, srv := range serveurs {
				srv.Shutdown(fin)
			}
			return nil
		case err := <-erreurs:
			if err != nil {
				log.Printf("page web : %v", err)
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// adresseLocale rend l'adresse locale par laquelle la requête est arrivée.
func adresseLocale(r *http.Request) (netip.Addr, bool) {
	a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return netip.Addr{}, false
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

func parmi(a netip.Addr, l func() []netip.Addr) bool {
	return l != nil && slices.ContainsFunc(l(), func(b netip.Addr) bool { return b.Unmap() == a })
}

// eth0Ouvert dit si le réglage du hub ouvre la page sur eth0.
func (a *appli) eth0Ouvert() bool { return a.s.Reglages().WebReseauClient == webReseauClient }

// aiguillerHTTP sert :80 : le Wi‑Fi de gestion, une redirection vers
// HTTPS sur eth0 si le réglage l'ouvre, rien ailleurs.
func (a *appli) aiguillerHTTP(h http.Handler, wifi, eth0 func() []netip.Addr) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, ok := adresseLocale(r)
		switch {
		case ok && parmi(ip, wifi):
			h.ServeHTTP(w, r.WithContext(avecInterface(r.Context(), interfaceWifi)))
		case ok && parmi(ip, eth0) && a.eth0Ouvert():
			// L'adresse locale, jamais l'en-tête Host, pour ne rediriger
			// que vers le boîtier.
			u := url.URL{Scheme: "https", Host: hoteURL(ip), Path: r.URL.Path, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
		default:
			interdire(w)
		}
	})
}

// aiguillerHTTPS sert :443 sur eth0 si le réglage l'ouvre.
func (a *appli) aiguillerHTTPS(h http.Handler, eth0 func() []netip.Addr) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, ok := adresseLocale(r)
		if !ok || !parmi(ip, eth0) || !a.eth0Ouvert() {
			interdire(w)
			return
		}
		h.ServeHTTP(w, r.WithContext(avecInterface(r.Context(), interfaceEth0)))
	})
}

func hoteURL(ip netip.Addr) string {
	if ip.Is6() {
		return "[" + ip.String() + "]"
	}
	return ip.String()
}

// entetes pose les en-têtes de sécurité, refuse un POST venu d'un autre
// site et interdit le cache hors des fichiers statiques.
func (a *appli) entetes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		en := w.Header()
		en.Set("Content-Security-Policy", csp)
		en.Set("X-Frame-Options", "DENY")
		en.Set("X-Content-Type-Options", "nosniff")
		// same-origin, pas no-referrer : servie en http sur une IP, la page
		// n'a pas Sec-Fetch-Site et no-referrer ferait envoyer Origin: null
		// à ses propres formulaires. Rien ne part vers l'extérieur.
		en.Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			en.Set("Cache-Control", "no-store")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !memeOrigine(r) {
			interdire(w)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// memeOrigine dit si une requête qui modifie vient de la page elle-même :
// Sec-Fetch-Site, sinon Origin, comparé à l'hôte demandé. Origin: null
// (cadre en bac à sable, redirection depuis ailleurs) est refusé.
func memeOrigine(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin" || s == "none"
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

// avecSession porte l'identité du technicien de la session dans le
// contexte. Sur eth0, seules la connexion et les fichiers statiques se
// passent de session : le mode client n'y est pas servi.
func (a *appli) avecSession(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := a.sessions.lire(r)
		if ok {
			r = r.WithContext(avecIdentite(r.Context(), id))
		} else if interfaceDe(r.Context()) == interfaceEth0 && r.URL.Path != "/connexion" && !strings.HasPrefix(r.URL.Path, "/static/") {
			versConnexion(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// certificat garde le certificat de la page (web/cert.pem, web/cle.pem,
// tirés par relais-agent etiquette --certificat), relu tant qu'il manque.
type certificat struct {
	mu   sync.Mutex
	cert *tls.Certificate
}

func (c *certificat) charger(dossier string) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.cert != nil {
			return c.cert, nil
		}
		cert, err := tls.LoadX509KeyPair(filepath.Join(dossier, "web", "cert.pem"), filepath.Join(dossier, "web", "cle.pem"))
		if err != nil {
			log.Printf("page web : certificat : %v", err)
			return nil, err
		}
		c.cert = &cert
		return c.cert, nil
	}
}
