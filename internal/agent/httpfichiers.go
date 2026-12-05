package agent

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// ServirHTTP sert les fichiers de f en HTTP, en lecture seule, sur adresse
// (« :8069 »), jusqu'à l'annulation de ctx : GET et HEAD, Range, aucun
// listing. Les connexions arrivées par le tunnel (relais0) sont fermées.
func ServirHTTP(ctx context.Context, adresse string, f *Fichiers) error {
	l, err := net.Listen("tcp", adresse)
	if err != nil {
		return err
	}
	return servirHTTP(ctx, l, f)
}

// ServirHTTPSur est ServirHTTP sur un écouteur déjà ouvert (port choisi
// par le système), qu'il ferme à la fin.
func ServirHTTPSur(ctx context.Context, l net.Listener, f *Fichiers) error {
	return servirHTTP(ctx, l, f)
}

// connexionParLeTunnel dit si c est arrivée par le tunnel ; remplacé en test.
var connexionParLeTunnel = func(c net.Conn) bool {
	local, ok := c.LocalAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	i, err := net.InterfaceByName(NomInterface)
	if err != nil {
		return false
	}
	adresses, err := i.Addrs()
	if err != nil {
		return false
	}
	for _, a := range adresses {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(local.IP) {
			return true
		}
	}
	return false
}

// ecouteHorsTunnel ferme aussitôt les connexions arrivées par le tunnel.
type ecouteHorsTunnel struct{ net.Listener }

func (e ecouteHorsTunnel) Accept() (net.Conn, error) {
	for {
		c, err := e.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if !connexionParLeTunnel(c) {
			return c, nil
		}
		c.Close()
	}
}

func servirHTTP(ctx context.Context, l net.Listener, f *Fichiers) error {
	srv := &http.Server{
		Handler:           handlerFichiers(f),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       time.Minute,
		ErrorLog:          log.Default(),
	}
	stop := context.AfterFunc(ctx, func() {
		c, fin := context.WithTimeout(context.Background(), 5*time.Second)
		defer fin()
		srv.Shutdown(c)
	})
	defer stop()
	err := srv.Serve(ecouteHorsTunnel{l})
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func handlerFichiers(f *Fichiers) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "méthode non permise", http.StatusMethodNotAllowed)
			return
		}
		nom, ok := strings.CutPrefix(r.URL.Path, "/")
		chemin, servi := f.Servi(nom, time.Now())
		if !ok || !servi {
			http.NotFound(w, r)
			return
		}
		fic, err := ouvrirLecture(chemin)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer fic.Close()
		st, err := fic.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", st.ModTime(), fic)
		if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
			log.Printf("http %s : lecture de %q, %d octets", r.RemoteAddr, nom, st.Size())
		} else if r.Method == http.MethodGet {
			log.Printf("http %s : lecture de %q (%s)", r.RemoteAddr, nom, r.Header.Get("Range"))
		}
	})
}
