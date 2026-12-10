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

// Ports of the page, replaced in tests.
var (
	adresseHTTP  = ":80"
	adresseHTTPS = ":443"
)

// Arrival interfaces of a request.
const (
	interfaceWifi = "wifi" // management Wi‑Fi, over HTTP
	interfaceEth0 = "eth0" // client network, over HTTPS and in technician mode
)

// webReseauClient is the value of the web_reseau_client setting that
// opens the page on eth0; any other value (no, empty) closes it.
const webReseauClient = "technicien"

// csp: no inline script, no page in a frame.
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"frame-ancestors 'none'; form-action 'self'; base-uri 'none'"

type cleInterface struct{}

func avecInterface(ctx context.Context, iface string) context.Context {
	return context.WithValue(ctx, cleInterface{}, iface)
}

// interfaceDe returns the arrival interface; without one, the Wi‑Fi.
func interfaceDe(ctx context.Context) string {
	if i, ok := ctx.Value(cleInterface{}).(string); ok {
		return i
	}
	return interfaceWifi
}

// Servir serves the page until the end of ctx: :80 on the wifi()
// addresses (management Wi‑Fi), :443 over HTTPS and :80 redirected on the
// eth0() addresses, according to the web_reseau_client setting. The
// addresses are reread at each request; without a certificate
// (web/cert.pem), eth0 is not served.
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
	// A taken port does not stop the other one: the service logs the error
	// when all have fallen.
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

// adresseLocale returns the local address through which the request
// arrived.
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

// eth0Ouvert says whether the hub's setting opens the page on eth0.
func (a *appli) eth0Ouvert() bool { return a.s.Reglages().WebReseauClient == webReseauClient }

// aiguillerHTTP serves :80: the management Wi‑Fi, a redirect to HTTPS on
// eth0 if the setting opens it, nothing elsewhere.
func (a *appli) aiguillerHTTP(h http.Handler, wifi, eth0 func() []netip.Addr) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, ok := adresseLocale(r)
		switch {
		case ok && parmi(ip, wifi):
			h.ServeHTTP(w, r.WithContext(avecInterface(r.Context(), interfaceWifi)))
		case ok && parmi(ip, eth0) && a.eth0Ouvert():
			// The local address, never the Host header, so as to redirect only to
			// the box.
			u := url.URL{Scheme: "https", Host: hoteURL(ip), Path: r.URL.Path, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
		default:
			interdire(w)
		}
	})
}

// aiguillerHTTPS serves :443 on eth0 if the setting opens it.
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

// entetes sets the security headers, refuses a POST coming from another
// site and forbids caching outside the static files.
func (a *appli) entetes(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		en := w.Header()
		en.Set("Content-Security-Policy", csp)
		en.Set("X-Frame-Options", "DENY")
		en.Set("X-Content-Type-Options", "nosniff")
		// same-origin, not no-referrer: served over http on an IP, the page has
		// no Sec-Fetch-Site and no-referrer would make it send Origin: null to
		// its own forms. Nothing goes out.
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

// memeOrigine says whether a modifying request comes from the page
// itself: Sec-Fetch-Site, otherwise Origin, compared with the requested
// host. Origin: null (sandboxed frame, redirect from elsewhere) is
// refused.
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

// avecSession carries the identity of the session's technician in the
// context. On eth0, only the login and the static files do without a
// session: client mode is not served there.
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

// certificat keeps the page's certificate (web/cert.pem, web/cle.pem,
// drawn by relais-agent etiquette --certificat), reread as long as it is
// missing.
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
