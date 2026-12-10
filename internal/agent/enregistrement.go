package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// DossierSessions holds the recorded local sessions, waiting to be
// dropped at the hub.
const DossierSessions = "sessions"

// Suffixes of a local session: the recording, its description, and the
// mark added to both once dropped (nothing is ever deleted).
const (
	suffixeCast   = ".cast"
	suffixeMeta   = ".json"
	suffixeEnvoye = ".envoye"
)

// tailleMaxCast bounds a local recording, below the hub's drop limit (64
// MiB): beyond it, the output is no longer kept.
var tailleMaxCast int64 = 63 << 20

// errCastPlein: the recording has reached tailleMaxCast.
var errCastPlein = errors.New("enregistrement plein, la suite n'est pas gardée")

// periodeDepot separates two drop passes when the link is up.
const periodeDepot = 5 * time.Minute

// enCours holds the local sessions still open (path without suffix):
// they are not sent.
var enCours = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// enregistrementLocal writes a local console session as asciicast v2
// (output only: what the technician types, passwords included, is not
// kept) and its SessionLocale description next to it.
type enregistrementLocal struct {
	mu     sync.Mutex
	base   string
	f      *os.File
	debut  time.Time
	meta   agentproto.SessionLocale
	reste  []byte // end of output cut in the middle of a UTF-8 character
	ecrits int64
	err    error
	close  bool
}

// nouvelEnregistrementLocal creates sessions/<date>-<port>.cast and its
// description.
func nouvelEnregistrementLocal(dossier, port string, utilisateurID int64, identifiant string, cols, lignes int) (*enregistrementLocal, error) {
	rep := filepath.Join(dossier, DossierSessions)
	if err := os.MkdirAll(rep, 0o700); err != nil {
		return nil, err
	}
	debut := time.Now()
	nom := debut.UTC().Format("20060102T150405Z") + "-" + filepath.Base(port)
	var f *os.File
	var base string
	for n := 1; ; n++ {
		base = filepath.Join(rep, nom)
		if n > 1 {
			base += "-" + strconv.Itoa(n)
		}
		var err error
		f, err = os.OpenFile(base+suffixeCast, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || n >= 100 {
			return nil, err
		}
	}
	if cols <= 0 || lignes <= 0 {
		cols, lignes = 80, 24
	}
	e := &enregistrementLocal{base: base, f: f, debut: debut, meta: agentproto.SessionLocale{
		Port: port, UtilisateurID: utilisateurID, Identifiant: identifiant, Debut: debut.Unix(),
	}}
	enCours.Lock()
	enCours.m[base] = true
	enCours.Unlock()
	entete, _ := json.Marshal(struct {
		Version   int    `json:"version"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Timestamp int64  `json:"timestamp"`
		Title     string `json:"title"`
	}{2, cols, lignes, debut.Unix(), port + " · " + identifiant})
	e.ligne(entete)
	if err := e.ecrireMeta(); err != nil {
		e.err = err
	}
	return e, nil
}

func (e *enregistrementLocal) ligne(b []byte) {
	if e.err != nil {
		return
	}
	if e.ecrits+int64(len(b))+1 > tailleMaxCast {
		e.err = errCastPlein
		return
	}
	n, err := e.f.Write(append(b, '\n'))
	e.ecrits += int64(n)
	if err != nil {
		e.err = err
	}
}

func (e *enregistrementLocal) ecrireMeta() error {
	b, err := json.Marshal(e.meta)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(e.base+suffixeMeta, append(b, '\n'))
}

// sortie records a chunk of output. A UTF-8 character split between two
// chunks is kept for the next one, so as not to corrupt it.
func (e *enregistrementLocal) sortie(p []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.close {
		return
	}
	e.meta.Octets += int64(len(p))
	b := append(e.reste, p...)
	n := len(b)
	for i := 1; i <= utf8.UTFMax-1 && i <= len(b); i++ {
		c := b[len(b)-i]
		if c < utf8.RuneSelf {
			break
		}
		if utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				n = len(b) - i
			}
			break
		}
	}
	e.reste = append([]byte(nil), b[n:]...)
	if n > 0 {
		var l bytes.Buffer
		enc := json.NewEncoder(&l)
		enc.SetEscapeHTML(false)
		enc.Encode([]any{json.Number(strconv.FormatFloat(time.Since(e.debut).Seconds(), 'f', 6, 64)), "o", string(b[:n])})
		e.ligne(bytes.TrimSuffix(l.Bytes(), []byte("\n")))
	}
}

// clore ends the recording: the session can be sent.
func (e *enregistrementLocal) clore() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.close {
		return
	}
	e.close = true
	if err := e.f.Close(); err != nil && e.err == nil {
		e.err = err
	}
	e.meta.Fin = max(time.Now().Unix(), e.meta.Debut)
	if err := e.ecrireMeta(); err != nil {
		log.Printf("session locale %s : %v", filepath.Base(e.base), err)
	}
	if e.err != nil {
		log.Printf("session locale %s : %v", filepath.Base(e.base), e.err)
	}
	enCours.Lock()
	delete(enCours.m, e.base)
	enCours.Unlock()
}

// lireMeta reads the description of a local session.
func lireMeta(chemin string) (agentproto.SessionLocale, error) {
	var m agentproto.SessionLocale
	b, err := agentclient.LireFichier(chemin)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

// Enregistrements drops the recorded local sessions at the hub
// (POST /agent/v1/sessions).
type Enregistrements struct {
	dossier string
	h       *http.Client
	urlBase func() string
	jeton   string
	// SurRevoque is called when the hub refuses a drop to a revoked box
	// (agentclient.EstRevoque); set before Surveiller.
	SurRevoque func()
}

// OuvrirEnregistrements returns the dropping of the sessions of
// dossier/sessions; urlBase returns the current /agent/v1 URL, h nil:
// default client.
func OuvrirEnregistrements(dossier string, h *http.Client, urlBase func() string, jeton string) (*Enregistrements, error) {
	if h == nil {
		h = &http.Client{}
	}
	return &Enregistrements{dossier: dossier, h: h, urlBase: urlBase, jeton: jeton}, nil
}

// Surveiller drops the pending sessions at each signal from connecte
// (link to the hub back) and every 5 min, until the end of ctx.
func (e *Enregistrements) Surveiller(ctx context.Context, connecte <-chan struct{}) {
	tic := time.NewTicker(periodeDepot)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-connecte:
		case <-tic.C:
		}
		if err := e.Deposer(ctx); err != nil && ctx.Err() == nil {
			log.Printf("dépôt des sessions locales : %v", err)
		}
	}
}

// Deposer sends each finished local session to the hub, then marks it
// .envoye after the 201 response; returns the first error.
func (e *Enregistrements) Deposer(ctx context.Context) error {
	casts, err := filepath.Glob(filepath.Join(e.dossier, DossierSessions, "*"+suffixeCast))
	if err != nil {
		return err
	}
	var premiere error
	for _, cast := range casts {
		base := strings.TrimSuffix(cast, suffixeCast)
		enCours.Lock()
		ouverte := enCours.m[base]
		enCours.Unlock()
		if ouverte {
			continue
		}
		if err := e.deposer(ctx, base); err != nil {
			if premiere == nil {
				premiere = fmt.Errorf("%s : %w", filepath.Base(base), err)
			}
			if ctx.Err() != nil {
				return premiere
			}
		}
	}
	return premiere
}

func (e *Enregistrements) deposer(ctx context.Context, base string) error {
	m, err := lireMeta(base + suffixeMeta)
	if err != nil {
		return err
	}
	f, err := agentclient.OuvrirFichier(base+suffixeCast, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if m.Fin == 0 {
		// Interrupted (power cut): end at the last write.
		if st, err := f.Stat(); err == nil {
			m.Fin = max(st.ModTime().Unix(), m.Debut)
		}
	}
	url := e.urlBase()
	if url == "" {
		return agentclient.ErrHorsLigne
	}
	if strings.HasPrefix(url, "ws") {
		url = "http" + strings.TrimPrefix(url, "ws")
	}
	meta, err := json.Marshal(m)
	if err != nil {
		return err
	}
	lecteur, ecrivain := io.Pipe()
	mp := multipart.NewWriter(ecrivain)
	go func() {
		err := mp.WriteField("meta", string(meta))
		if err == nil {
			var w io.Writer
			if w, err = mp.CreateFormFile("cast", filepath.Base(base)+suffixeCast); err == nil {
				if _, err = io.Copy(w, f); err == nil {
					err = mp.Close()
				}
			}
		}
		ecrivain.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(url, "/")+"/sessions", lecteur)
	if err != nil {
		lecteur.Close()
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.jeton)
	req.Header.Set("Content-Type", mp.FormDataContentType())
	res, err := e.h.Do(req)
	if err != nil {
		return err
	}
	if agentclient.EstRevoque(res) {
		res.Body.Close()
		if e.SurRevoque != nil {
			e.SurRevoque()
		}
		return agentclient.ErrRevoque
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		return fmt.Errorf("réponse %d", res.StatusCode)
	}
	if err := os.Rename(base+suffixeCast, base+suffixeCast+suffixeEnvoye); err != nil {
		return err
	}
	return os.Rename(base+suffixeMeta, base+suffixeMeta+suffixeEnvoye)
}
