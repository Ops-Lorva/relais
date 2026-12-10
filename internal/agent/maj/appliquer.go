package maj

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// Appliquer is "relais-agent maj appliquer", as root (relais-maj.service):
// the request dropped by the agent is taken (renamed, never replayed),
// the package checked again with root's copy of the trusted keys
// (racineConfiance, never relais's confiance.json), the current package
// kept in maj/paquets/, the new one installed with dpkg -i; without a
// healthy file from the new version within delaiSain, the previous one is
// reinstalled. The result goes into maj/etat.json; error if the new
// version does not run.
//
// The agent (relais account) holds maj/: nothing in it is followed
// through a link, the kept packages belong to root (os.Root), and dpkg
// only reads verified copies in a temporary folder owned by root.
func Appliquer(dossier string) error { return appliquerDemande(dossier, versionCourante) }

// appliquerDemande is Appliquer by the binary of the current version.
func appliquerDemande(dossier, courant string) error {
	chemin := filepath.Join(dossier, Dossier, FichierDemande)
	b, err := agentclient.LireFichier(chemin)
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("maj : aucune demande")
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Rename(chemin, fmt.Sprintf("%s.%d", chemin, maintenant().UnixNano())); err != nil {
		return err
	}
	var d demande
	var e etatMaj
	if err := json.Unmarshal(b, &d); err != nil {
		e = etatMaj{MajEtat: agentproto.MajEtat{Etat: agentproto.MajErreur, Version: courant,
			Raison: fmt.Sprintf("%v : %v", ErrDemande, err)}}
	} else {
		e = appliquer(dossier, d, courant)
	}
	if err := ecrireEtat(dossier, e, ecrireLisible); err != nil {
		log.Printf("maj : %s : %v", fichierEtat, err)
	}
	log.Printf("maj : paquet %d (%s) : %s, %s tourne %s", d.ID, d.Version, e.Etat, e.Version, e.Raison)
	if e.Etat != agentproto.MajOK {
		return fmt.Errorf("maj : %s : %s", e.Etat, e.Raison)
	}
	return nil
}

// appliquer installs d's package and returns the final state.
func appliquer(dossier string, d demande, courant string) etatMaj {
	etat := func(et, version, raison string) etatMaj {
		return etatMaj{MajEtat: agentproto.MajEtat{ID: d.ID, Etat: et, Version: version, Raison: raison}}
	}
	erreur := func(err error) etatMaj { return etat(agentproto.MajErreur, courant, err.Error()) }
	if err := valider(d.MajAgent); err != nil {
		return erreur(err)
	}
	// Never backwards nor in place: a compromised hub does not take the box
	// back to an older signed version (red team J5). The automatic rollback,
	// further down, does not go through a request.
	if comparerVersions(d.Version, courant) <= 0 {
		return erreur(fmt.Errorf("%w : %s, %s tourne", ErrRetrogradation, d.Version, courant))
	}
	en := etat(agentproto.MajApplique, courant, "")
	en.Lien = d.Lien
	if err := ecrireEtat(dossier, en, ecrireLisible); err != nil {
		log.Printf("maj : %s : %v", fichierEtat, err)
	}

	paquets, err := ouvrirPaquets(filepath.Join(dossier, Dossier))
	if err != nil {
		return erreur(err)
	}
	defer paquets.Close()
	attente, err := os.MkdirTemp("", "relais-maj-")
	if err != nil {
		return erreur(err)
	}
	defer os.RemoveAll(attente)

	if err := scripts.SynchroniserRacine(dossier, racineConfiance); err != nil {
		return erreur(fmt.Errorf("clés de confiance de root : %w", err))
	}
	nouveau, err := verifierNouveau(dossier, racineConfiance, attente, d.MajAgent)
	if err != nil {
		return erreur(err)
	}
	precedent, err := garderCourant(paquets, attente, courant, d.Arch)
	if err != nil {
		return erreur(fmt.Errorf("paquet %s introuvable, pas de retour possible : %w", courant, err))
	}
	if err := garderFichier(paquets, nouveau, d.SHA256); err != nil {
		return erreur(err)
	}

	debut := maintenant()
	raison := ""
	if err := dpkg(nouveau); err != nil {
		raison = "dpkg -i " + d.Version + " : " + err.Error()
	} else if attendreSain(d.Version, debut) {
		return etat(agentproto.MajOK, d.Version, "")
	} else {
		raison = fmt.Sprintf("pas sain en %d s", int(delaiSain/time.Second))
	}
	if err := dpkg(precedent); err != nil {
		return etat(agentproto.MajErreur, courant, raison+" ; retour à "+courant+" impossible : "+err.Error())
	}
	return etat(agentproto.MajRetour, courant, raison)
}

// ouvrirPaquets opens maj/paquets/, created as root if missing. A link,
// or a folder owned by someone else, is refused.
func ouvrirPaquets(d string) (*os.Root, error) {
	p := filepath.Join(d, dossierPaquets)
	if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s n'est pas un dossier", p)
	}
	r, err := os.OpenRoot(p)
	if err != nil {
		return nil, err
	}
	fi, err := r.Stat(".")
	if err == nil && !os.SameFile(st, fi) {
		err = fmt.Errorf("%s remplacé pendant l'ouverture", p)
	}
	if err == nil {
		if s, ok := fi.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Geteuid() {
			err = fmt.Errorf("%s n'appartient pas à l'aide de mise à jour", p)
		}
	}
	if err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// verifierNouveau copies the package dropped by the agent into attente,
// without following a link, and checks it again: size, hash, signature
// with root's copy of the keys (racine). Returns the path of the copy.
func verifierNouveau(dossier, racine, attente string, m agentproto.MajAgent) (string, error) {
	src, err := agentclient.OuvrirFichier(filepath.Join(dossier, Dossier, nomPaquet(m.Version, m.Arch)), os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer src.Close()
	chemin := filepath.Join(attente, nomPaquet(m.Version, m.Arch))
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := verifierCopie(racine, m, src, f); err != nil {
		return "", err
	}
	return chemin, f.Close()
}

// garderCourant makes sure the package of the running version is kept
// (already kept, otherwise copied from the APT cache or downloaded from
// the APT repository and authenticated by its signed index) and returns a
// copy of it in attente, for a rollback.
func garderCourant(paquets *os.Root, attente, version, arch string) (string, error) {
	nom := nomPaquet(version, arch)
	if _, err := paquets.Lstat(nom); errors.Is(err, fs.ErrNotExist) {
		if !motifVersion.MatchString(version) {
			return "", fmt.Errorf("version %q sans paquet", version)
		}
		if err := garderDepuisAPT(paquets, nom); err != nil {
			log.Printf("maj : %s absent du cache APT (%v), pris dans le dépôt APT", nom, err)
			if err := garderDepuisDepot(paquets, version, arch, nom); err != nil {
				return "", err
			}
		}
	} else if err != nil {
		return "", err
	}
	src, err := paquets.OpenFile(nom, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer src.Close()
	chemin := filepath.Join(attente, nom)
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, src); err != nil {
		return "", err
	}
	return chemin, f.Close()
}

func garderDepuisAPT(paquets *os.Root, nom string) error {
	f, err := agentclient.OuvrirFichier(filepath.Join(cacheAPT, nom), os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return garder(paquets, nom, f, "")
}

// depotAgent returns the APT repository of the current package and its
// keys: those of RELAIS_AGENT_APT_URL and RELAIS_AGENT_APT_KEY_FILE,
// otherwise the official one.
func depotAgent() (depotapt.Depot, error) {
	d := depotapt.Depot{URL: urlDepot, Lire: func(_ context.Context, u string, max int64) ([]byte, error) {
		corps, err := lireURL(u, max+1)
		if err != nil {
			return nil, err
		}
		defer corps.Close()
		b, err := io.ReadAll(corps)
		if err == nil && int64(len(b)) > max {
			err = fmt.Errorf("%s : plus de %d octets", u, max)
		}
		return b, err
	}}
	if v := os.Getenv("RELAIS_AGENT_APT_URL"); v != "" {
		d.URL = v
	}
	cle := clesDepot
	if v := os.Getenv("RELAIS_AGENT_APT_KEY_FILE"); v != "" {
		b, err := os.ReadFile(v)
		if err != nil {
			return d, fmt.Errorf("RELAIS_AGENT_APT_KEY_FILE : %w", err)
		}
		cle = b
	}
	var err error
	d.Cles, err = depotapt.Cles(cle)
	return d, err
}

// garderDepuisDepot downloads the package of the given version and
// architecture from the APT repository and keeps it only if it has the
// hash of the signed index (InRelease, Packages).
func garderDepuisDepot(paquets *os.Root, version, arch, nom string) error {
	d, err := depotAgent()
	if err != nil {
		return err
	}
	ctx, annuler := context.WithTimeout(context.Background(), 10*time.Minute)
	defer annuler()
	e, err := d.Paquet(ctx, "relais-agent", version, arch)
	if err != nil {
		return err
	}
	deb, err := d.Lire(ctx, strings.TrimRight(d.URL, "/")+"/"+e.Fichier, tailleMaxPaquet)
	if err != nil {
		return err
	}
	if err := e.Verifier(deb); err != nil {
		return err
	}
	return garder(paquets, nom, bytes.NewReader(deb), e.SHA256)
}

// lireURL returns the body of u, bounded to max bytes.
func lireURL(u string, max int64) (io.ReadCloser, error) {
	client := &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != via[0].URL.Scheme {
			return fmt.Errorf("redirection refusée vers %s", req.URL.Redacted())
		}
		return nil
	}}
	res, err := client.Get(u)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s : %s", u, res.Status)
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, max), res.Body}, nil
}

// garderFichier keeps the verified copy chemin in paquets/.
func garderFichier(paquets *os.Root, chemin, attendu string) error {
	f, err := os.Open(chemin)
	if err != nil {
		return err
	}
	defer f.Close()
	return garder(paquets, filepath.Base(chemin), f, attendu)
}

// garder writes src into paquets/nom (expected hash attendu if given). A
// package already kept is never replaced: identical, it stays; different,
// it is an error.
func garder(paquets *os.Root, nom string, src io.Reader, attendu string) error {
	tmp := ".entrant-" + nom
	f, err := paquets.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			paquets.Remove(tmp)
		}
	}()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), src); err != nil {
		return err
	}
	somme := hex.EncodeToString(h.Sum(nil))
	if attendu != "" && somme != attendu {
		return fmt.Errorf("%s : %w", nom, ErrEmpreinte)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if g, err := paquets.ReadFile(nom); err == nil {
		if e := sha256.Sum256(g); hex.EncodeToString(e[:]) != somme {
			return fmt.Errorf("%s déjà gardé avec un autre contenu, jamais remplacé", nom)
		}
		return nil // identical: the incoming copy goes
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := paquets.Rename(tmp, nom); err != nil {
		return err
	}
	ok = true
	return nil
}

// dpkg installs package chemin.
func dpkg(chemin string) error {
	cmd := exec.Command(cheminDpkg, "-i", chemin)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	out, err := cmd.CombinedOutput()
	log.Printf("maj : dpkg -i %s :\n%s", filepath.Base(chemin), out)
	if err != nil {
		l := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
		return fmt.Errorf("%v : %s", err, l[len(l)-1])
	}
	return nil
}

// attendreSain waits delaiSain for the version to write the healthy file
// after debut.
func attendreSain(version string, debut time.Time) bool {
	fin := maintenant().Add(delaiSain)
	for {
		var s sain
		if b, err := agentclient.LireFichier(cheminSain); err == nil && json.Unmarshal(b, &s) == nil &&
			s.Version == version && s.Heure >= debut.Unix() {
			return true
		}
		if !maintenant().Before(fin) {
			return false
		}
		time.Sleep(periodeSain)
	}
}

// ecrireLisible atomically replaces chemin with b, in 0644: written by
// root in maj/, read back by the agent. Never through a link.
func ecrireLisible(chemin string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(chemin), "."+filepath.Base(chemin)+".*")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err := f.Chmod(0o644); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), chemin); err != nil {
		return err
	}
	ok = true
	return nil
}

// Confiance is "relais-agent maj confiance", as root
// (relais-maj-confiance.service, on each change of confiance.json): root's
// copy of the keys takes the first key as soon as it appears (empty
// copy), then only proven rotations, like Appliquer. The window in which a
// compromised relais account could slip in its key before root's first
// pass thus closes on the first key received (red team J5).
func Confiance(dossier string) error {
	return scripts.SynchroniserRacine(dossier, racineConfiance)
}

// Accepter is "sudo relais-agent maj accepter <empreinte>": root adds to
// its copy of the trusted keys the key of confiance.json (trusted or
// pending) with the given SHA256 fingerprint, compared with the hub's;
// par is the account that ran it. Returns the key's id.
func Accepter(dossier, empreinte, par string) (string, error) {
	id, err := scripts.AccepterRacine(dossier, racineConfiance, empreinte, par)
	if errors.Is(err, scripts.ErrInconnu) {
		return "", ErrEmpreinteInconnue
	}
	return id, err
}

// ErrEmpreinteInconnue: no key received from the hub has the typed
// fingerprint.
var ErrEmpreinteInconnue = errors.New("maj : aucune mise à jour en attente avec cette empreinte")
