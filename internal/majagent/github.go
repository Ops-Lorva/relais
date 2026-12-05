package majagent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// Dépôt public des Releases de l'agent, lu sans jeton. Variables pour les
// tests (faux GitHub local).
var (
	apiGitHub    = "https://api.github.com"
	clientGitHub = nouveauClient()
)

const depotPublic = "Ops-Lorva/relais"

// tailleMaxListe borne la réponse de l'API.
const tailleMaxListe = 4 << 20

// nouveauClient rend un client HTTPS sans proxy implicite ni jeton, qui
// suit au plus 5 redirections, toutes en HTTPS (les fichiers joints
// passent par un hôte de stockage de GitHub).
func nouveauClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			ForceAttemptHTTP2:     true,
		},
		Timeout: 5 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("trop de redirections")
			}
			if r.URL.Scheme != "https" {
				return errors.New("redirection hors HTTPS refusée")
			}
			return nil
		},
	}
}

// Release est une Release agent-* du dépôt public. Debs : URL du paquet
// par architecture.
type Release struct {
	Version    string
	Preversion bool
	Publiee    int64
	Debs       map[string]string
}

// Archs rend les architectures de la Release, triées.
func (r Release) Archs() []string {
	var l []string
	for a := range r.Debs {
		l = append(l, a)
	}
	slices.Sort(l)
	return l
}

// lire envoie un GET et rend au plus max octets du corps ; un code autre
// que 200 est une erreur.
func lire(ctx context.Context, adresse string, max int64) ([]byte, error) {
	u, err := url.Parse(adresse)
	if err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("%w : adresse HTTPS attendue", ErrGitHub)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, adresse, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "relais-hub")
	resp, err := clientGitHub.Do(r)
	if err != nil {
		return nil, fmt.Errorf("%w : %v", ErrGitHub, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w : %s : %s", ErrGitHub, u.Path, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, fmt.Errorf("%w : %v", ErrGitHub, err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w : %s : plus de %d octets", ErrGitHub, u.Path, max)
	}
	return b, nil
}

// Releases rend les Releases agent-* publiées (ni brouillon, ni autre
// préfixe) du dépôt public, la plus récente d'abord.
func Releases(ctx context.Context) ([]Release, error) {
	b, err := lire(ctx, apiGitHub+"/repos/"+depotPublic+"/releases?per_page=50", tailleMaxListe)
	if err != nil {
		return nil, err
	}
	var brutes []struct {
		Tag        string    `json:"tag_name"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
		Publiee    time.Time `json:"published_at"`
		Assets     []struct {
			Nom string `json:"name"`
			URL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &brutes); err != nil {
		return nil, fmt.Errorf("%w : réponse illisible", ErrGitHub)
	}
	var l []Release
	for _, x := range brutes {
		v, ok := strings.CutPrefix(x.Tag, "agent-")
		if !ok || x.Draft || !motifVersion.MatchString(v) {
			continue
		}
		r := Release{Version: v, Preversion: x.Prerelease, Publiee: x.Publiee.Unix(), Debs: map[string]string{}}
		for _, a := range x.Assets {
			if version, arch, err := lireNom(a.Nom); err == nil && version == v {
				r.Debs[arch] = a.URL
			}
		}
		l = append(l, r)
	}
	slices.SortStableFunc(l, func(a, b Release) int { return comparerVersions(b.Version, a.Version) })
	return l, nil
}

// depot rend le dépôt APT dont l'index signé authentifie les paquets
// récupérés : celui de la configuration, sinon l'officiel, avec sa clé.
func depot(d *app.Deps) (depotapt.Depot, error) {
	dp := depotapt.Depot{URL: depotapt.URLOfficielle, Lire: lire}
	if d.Cfg.DepotAgent != "" {
		dp.URL = d.Cfg.DepotAgent
	}
	cle := depotapt.CleOfficielle
	if len(d.Cfg.ClesDepotAgent) > 0 {
		cle = d.Cfg.ClesDepotAgent
	}
	var err error
	dp.Cles, err = depotapt.Cles(cle)
	return dp, err
}

// importerRelease télécharge les paquets de la Release agent-<version>,
// les authentifie par l'index signé du dépôt APT (le SHA256SUMS de la
// Release, non signé, n'est pas lu) et les garde, chiffrés. Tout ou rien :
// un paquet absent de l'index ou différent ne garde aucun paquet
// (ErrSommes).
func importerRelease(ctx context.Context, d *app.Deps, u *app.Utilisateur, version string) ([]Paquet, error) {
	l, err := Releases(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(r Release) bool { return r.Version == version })
	if i < 0 || len(l[i].Debs) == 0 {
		return nil, ErrIntrouvable
	}
	r := l[i]
	dp, err := depot(d)
	if err != nil {
		return nil, err
	}
	debs := map[string][]byte{}
	for _, arch := range r.Archs() {
		nom := "relais-agent_" + version + "_" + arch + ".deb"
		e, err := dp.Paquet(ctx, "relais-agent", version, arch)
		if errors.Is(err, depotapt.ErrIndex) || errors.Is(err, depotapt.ErrAbsent) {
			return nil, fmt.Errorf("%w : %s : %v", ErrSommes, nom, err)
		} else if err != nil {
			return nil, err
		}
		deb, err := lire(ctx, r.Debs[arch], tailleMaxPaquet)
		if err != nil {
			return nil, err
		}
		if err := e.Verifier(deb); err != nil {
			return nil, fmt.Errorf("%w : %v", ErrSommes, err)
		}
		debs[arch] = deb
	}
	var avant int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM majs_agent WHERE version = ?`, version).Scan(&avant); err != nil {
		return nil, err
	}
	var ps []Paquet
	for _, arch := range r.Archs() {
		p, err := ajouterPaquet(ctx, d, u, version, arch, OrigineGitHub, debs[arch])
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	if avant < len(ps) {
		journaliser(ctx, d, u, nil, "majagent.audit.fetched", version)
	}
	return ps, nil
}

// releasesEnCache rend la liste des Releases, relue au plus toutes les
// 15 min (10 s au plus pour la page) ; l'erreur de la dernière lecture est
// rendue avec la liste précédente.
func (s *service) releasesEnCache(ctx context.Context) ([]Release, error) {
	s.cache.Lock()
	defer s.cache.Unlock()
	if !s.cache.le.IsZero() && s.maintenant().Sub(s.cache.le) < 15*time.Minute {
		return s.cache.releases, s.cache.err
	}
	ctx, annuler := context.WithTimeout(ctx, 10*time.Second)
	defer annuler()
	l, err := Releases(ctx)
	s.cache.le, s.cache.err = s.maintenant(), err
	if err == nil {
		s.cache.releases = l
	} else {
		logf("Releases : %v", err)
	}
	return s.cache.releases, err
}
