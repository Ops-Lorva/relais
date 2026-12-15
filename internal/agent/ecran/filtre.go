package ecran

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

const delaiFiltre = 10 * time.Second

// Filtre is the browser's HTTP proxy, on loopback: it only relays to a
// literal address (agentproto.HoteWebPermis: private or public) outside
// the forbidden networks. A name, loopback, link-local, the box itself
// and its tunnels answer 403: nothing is resolved, and a page never
// reaches the box's own services.
type Filtre struct {
	net.Listener
	interdits []netip.Prefix
	serveur   *http.Server
	transport *http.Transport
}

// EcouterFiltre starts the filter on a free loopback port.
func EcouterFiltre(interdits []netip.Prefix) (*Filtre, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &Filtre{Listener: l, interdits: interdits}
	f.transport = &http.Transport{Proxy: nil, DialContext: f.composer, ResponseHeaderTimeout: 60 * time.Second,
		MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second, DisableCompression: true}
	f.serveur = &http.Server{Handler: f, ReadHeaderTimeout: delaiFiltre}
	go f.serveur.Serve(l)
	return f, nil
}

// Close stops the filter and cuts its connections.
func (f *Filtre) Close() error {
	f.transport.CloseIdleConnections()
	return f.serveur.Close()
}

// Permis says whether hote ("address:port") may be reached.
func (f *Filtre) Permis(hote string) bool {
	ap, ok := agentproto.HoteWebPermis(hote)
	if !ok {
		return false
	}
	for _, p := range f.interdits {
		if p.Contains(ap.Addr()) {
			return false
		}
	}
	return true
}

// composer is the only way out: it checks the address again.
func (f *Filtre) composer(ctx context.Context, reseau, adresse string) (net.Conn, error) {
	if !f.Permis(adresse) {
		return nil, &net.AddrError{Err: RaisonCibleRefusee, Addr: adresse}
	}
	d := net.Dialer{Timeout: delaiFiltre}
	return d.DialContext(ctx, "tcp", adresse)
}

func refuser(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	io.WriteString(w, "Relais : adresse refusée (adresse IP attendue, les noms ne sont pas résolus).\nRelais: address refused (an IP address is expected, names are not resolved).\n")
}

func (f *Filtre) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		f.tunnel(w, r)
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		refuser(w)
		return
	}
	hote := r.URL.Host
	if r.URL.Port() == "" {
		hote = net.JoinHostPort(r.URL.Hostname(), "80")
	}
	if !f.Permis(hote) {
		refuser(w)
		return
	}
	sortie := r.Clone(r.Context())
	sortie.RequestURI = ""
	for _, e := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
		sortie.Header.Del(e)
	}
	rep, err := f.transport.RoundTrip(sortie)
	if err != nil {
		http.Error(w, "Relais : équipement injoignable.\nRelais: device unreachable.", http.StatusBadGateway)
		return
	}
	defer rep.Body.Close()
	for k, v := range rep.Header {
		if k == "Connection" || k == "Keep-Alive" || k == "Proxy-Authenticate" || k == "Transfer-Encoding" {
			continue
		}
		w.Header()[k] = v
	}
	w.WriteHeader(rep.StatusCode)
	io.Copy(w, rep.Body)
}

// tunnel serves CONNECT (https, encrypted WebSocket): bytes as is.
func (f *Filtre) tunnel(w http.ResponseWriter, r *http.Request) {
	if !f.Permis(r.Host) {
		refuser(w)
		return
	}
	loin, err := f.composer(r.Context(), "tcp", r.Host)
	if err != nil {
		http.Error(w, "Relais : équipement injoignable.", http.StatusBadGateway)
		return
	}
	defer loin.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT", http.StatusInternalServerError)
		return
	}
	pres, tampon, err := hj.Hijack()
	if err != nil {
		return
	}
	defer pres.Close()
	pres.SetDeadline(time.Time{})
	if _, err := io.WriteString(pres, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	fini := make(chan struct{}, 2)
	go func() { io.Copy(loin, tampon); fini <- struct{}{} }()
	go func() { io.Copy(pres, loin); fini <- struct{}{} }()
	<-fini
}
