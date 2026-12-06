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

// Appliquer est « relais-agent maj appliquer », en root
// (relais-maj.service) : la demande déposée par l'agent est prise (renommée,
// jamais rejouée), le paquet revérifié avec la copie root des clés de
// confiance (racineConfiance, jamais confiance.json de relais), le paquet
// courant gardé dans maj/paquets/, le nouveau installé par dpkg -i ; sans
// fichier sain de la nouvelle version dans delaiSain, le précédent est
// réinstallé. Le résultat va dans maj/etat.json ; erreur si la nouvelle
// version ne tourne pas.
//
// L'agent (compte relais) tient maj/ : rien n'y est suivi à travers un
// lien, les paquets gardés sont à root (os.Root), et dpkg ne lit que des
// copies vérifiées dans un dossier temporaire à root.
func Appliquer(dossier string) error { return appliquerDemande(dossier, versionCourante) }

// appliquerDemande est Appliquer par le binaire de version courant.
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

// appliquer installe le paquet de d et rend l'état final.
func appliquer(dossier string, d demande, courant string) etatMaj {
	etat := func(et, version, raison string) etatMaj {
		return etatMaj{MajEtat: agentproto.MajEtat{ID: d.ID, Etat: et, Version: version, Raison: raison}}
	}
	erreur := func(err error) etatMaj { return etat(agentproto.MajErreur, courant, err.Error()) }
	if err := valider(d.MajAgent); err != nil {
		return erreur(err)
	}
	// Jamais en arrière ni sur place : un hub compromis ne ramène pas le
	// boîtier à une version signée plus ancienne (red team J5). Le retour
	// automatique, plus bas, ne passe pas par une demande.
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

// ouvrirPaquets ouvre maj/paquets/, créé à root s'il manque. Un lien, ou
// un dossier d'un autre propriétaire, est refusé.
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

// verifierNouveau copie le paquet déposé par l'agent dans attente, sans
// suivre de lien, et le revérifie : taille, empreinte, signature avec la
// copie root des clés (racine). Rend le chemin de la copie.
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

// garderCourant s'assure que le paquet de la version qui tourne est gardé
// (déjà gardé, sinon copié depuis le cache APT ou téléchargé depuis le
// dépôt APT et authentifié par son index signé) et en rend une copie dans
// attente, pour un retour.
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

// depotAgent rend le dépôt APT du paquet courant et ses clés : ceux de
// RELAIS_AGENT_APT_URL et RELAIS_AGENT_APT_KEY_FILE, sinon l'officiel.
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

// garderDepuisDepot télécharge le paquet de version et d'architecture
// données dans le dépôt APT et ne le garde que s'il a l'empreinte de
// l'index signé (InRelease, Packages).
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

// lireURL rend le corps de u, borné à max octets.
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

// garderFichier garde la copie vérifiée chemin dans paquets/.
func garderFichier(paquets *os.Root, chemin, attendu string) error {
	f, err := os.Open(chemin)
	if err != nil {
		return err
	}
	defer f.Close()
	return garder(paquets, filepath.Base(chemin), f, attendu)
}

// garder écrit src dans paquets/nom (empreinte attendu si elle est
// donnée). Un paquet déjà gardé n'est jamais remplacé : identique, il
// reste ; différent, c'est une erreur.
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
		return nil // identique : la copie entrante part
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := paquets.Rename(tmp, nom); err != nil {
		return err
	}
	ok = true
	return nil
}

// dpkg installe le paquet chemin.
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

// attendreSain attend delaiSain que la version écrive le fichier sain
// après debut.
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

// ecrireLisible remplace chemin par b de façon atomique, en 0644 : écrit
// par root dans maj/, relu par l'agent. Jamais à travers un lien.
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

// Confiance est « relais-agent maj confiance », en root
// (relais-maj-confiance.service, à chaque changement de confiance.json) :
// la copie root des clés prend la première clé dès qu'elle apparaît (copie
// vide), puis seulement les rotations prouvées, comme Appliquer. La
// fenêtre où un compte relais compromis glisserait sa clé avant le premier
// passage de root se referme ainsi à la première clé reçue (red team J5).
func Confiance(dossier string) error {
	return scripts.SynchroniserRacine(dossier, racineConfiance)
}

// Accepter est « sudo relais-agent maj accepter <empreinte> » : root ajoute
// à sa copie des clés de confiance la clé de confiance.json (de confiance
// ou en attente) d'empreinte SHA256 donnée, comparée avec celle du hub ;
// par est le compte qui l'a lancée. Rend l'id de la clé.
func Accepter(dossier, empreinte, par string) (string, error) {
	id, err := scripts.AccepterRacine(dossier, racineConfiance, empreinte, par)
	if errors.Is(err, scripts.ErrInconnu) {
		return "", ErrEmpreinteInconnue
	}
	return id, err
}

// ErrEmpreinteInconnue : aucune clé reçue du hub n'a l'empreinte tapée.
var ErrEmpreinteInconnue = errors.New("maj : aucune mise à jour en attente avec cette empreinte")
