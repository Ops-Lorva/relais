package agent

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Dossiers et fichiers des fichiers préparés, dans le dossier d'état.
const (
	dossierCache   = "fichiers" // <sha512[:16]>-<nom>, .partiel, .rejete
	DossierDepots  = "depots"   // écritures TFTP des équipements
	fichierIndex   = "fichiers.json"
	extPartiel     = ".partiel"
	extRejete      = ".rejete"
	margePlace     = 20 // place libre exigée : taille + taille/margePlace (5 %)
	tailleTampon   = 256 << 10
	delaiConnexion = 30 * time.Second
)

// Raisons d'échec d'une préparation, envoyées telles quelles dans
// fichier.erreur.
var (
	ErrPlaceInsuffisante = errors.New("place insuffisante")
	ErrEmpreinte         = errors.New("empreinte")
	ErrTelechargement    = errors.New("telechargement")
	ErrNomInvalide       = errors.New("nom invalide")
)

// fichierCache est un fichier vérifié du cache, gardé dans fichiers.json.
type fichierCache struct {
	agentproto.FichierLocal
	MD5     string `json:"md5"`
	Fichier string `json:"fichier"` // nom dans fichiers/
}

// Fichiers est le cache des fichiers préparés par le hub et la fenêtre
// pendant laquelle chacun est servi en TFTP et en HTTP.
type Fichiers struct {
	dossier string
	http    *http.Client
	urlBase func() string
	jeton   string
	// placeLibre rend la place libre sous un dossier ; remplacé en test.
	placeLibre func(string) (uint64, error)
	// SurRevoque est appelé quand le hub refuse un téléchargement à un
	// boîtier révoqué (agentclient.EstRevoque) ; posé avant tout Gerer.
	SurRevoque func()
	// Annoncer remonte fichier.depose au hub, ou le garde en file hors
	// ligne ; posé avant ServirTFTP. nil : aucune annonce.
	Annoncer func(agentproto.Message) error

	telechargement sync.Mutex    // un téléchargement à la fois
	remontee       sync.Mutex    // dépôts TFTP : une remontée à la fois
	reveil         chan struct{} // un dépôt TFTP vient d'arriver

	mu    sync.Mutex
	index map[string]fichierCache // par nom servi
}

// OuvrirFichiers ouvre le cache du dossier d'état. urlBase rend l'URL
// /agent/v1 du hub à utiliser (tunnel ou secours) ; le fichier est pris
// sous <urlBase>/files/{id}, avec le jeton du boîtier.
func OuvrirFichiers(dossier string, h *http.Client, urlBase func() string, jeton string) (*Fichiers, error) {
	for _, d := range []string{dossierCache, DossierDepots} {
		if err := os.MkdirAll(filepath.Join(dossier, d), 0o700); err != nil {
			return nil, err
		}
	}
	if h == nil {
		h = http.DefaultClient
	}
	f := &Fichiers{dossier: dossier, http: h, urlBase: urlBase, jeton: jeton, placeLibre: placeLibre, index: map[string]fichierCache{},
		reveil: make(chan struct{}, 1)}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierIndex))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		var l []fichierCache
		if err := json.Unmarshal(b, &l); err != nil {
			return nil, fmt.Errorf("agent: %s illisible : %w", fichierIndex, err)
		}
		for _, c := range l {
			if nomServiValide(c.Nom) && nomServiValide(c.Fichier) {
				f.index[c.Nom] = c
			}
		}
	}
	return f, nil
}

func placeLibre(dossier string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dossier, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// nomServiValide : un seul niveau, sans séparateur, sans « .. » ni octet nul.
func nomServiValide(nom string) bool {
	return nom != "" && nom != "." && !strings.Contains(nom, "..") &&
		!strings.ContainsAny(nom, "/\\\x00")
}

func hexValide(s string, n int) bool {
	if len(s) != n {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Preparer télécharge le fichier m (avec reprise d'un .partiel), vérifie
// sa taille, son SHA-512 et son MD5, puis le sert jusqu'à m.Jusqua. Un
// fichier faux est renommé en .rejete et jamais servi. Un fichier déjà en
// cache n'est pas retéléchargé : sa fenêtre est seulement prolongée.
func (f *Fichiers) Preparer(ctx context.Context, m agentproto.FichierPreparer) error {
	if !nomServiValide(m.Nom) {
		return ErrNomInvalide
	}
	m.SHA512 = strings.ToLower(m.SHA512)
	m.MD5 = strings.ToLower(m.MD5)
	if !hexValide(m.SHA512, 2*sha512.Size) || !hexValide(m.MD5, 2*md5.Size) || m.Taille < 0 {
		return ErrEmpreinte
	}
	f.telechargement.Lock()
	defer f.telechargement.Unlock()

	nomCache := m.SHA512[:16] + "-" + m.Nom
	final := filepath.Join(f.dossier, dossierCache, nomCache)
	f.mu.Lock()
	c, connu := f.index[m.Nom]
	f.mu.Unlock()
	if connu && c.SHA512 == m.SHA512 && c.MD5 == m.MD5 && c.Fichier == nomCache {
		if st, err := os.Stat(final); err == nil && st.Mode().IsRegular() && st.Size() == m.Taille {
			return f.retenir(m, nomCache)
		}
	}

	partiel := final + extPartiel
	deja := int64(0)
	if st, err := os.Lstat(partiel); err == nil && st.Mode().IsRegular() && st.Size() <= m.Taille {
		deja = st.Size()
	}
	libre, err := f.placeLibre(filepath.Join(f.dossier, dossierCache))
	if err != nil {
		return err
	}
	if libre < uint64(m.Taille-deja)+uint64(m.Taille/margePlace) {
		return ErrPlaceInsuffisante
	}

	sha, md := sha512.New(), md5.New()
	sortie, deja, err := f.reprendre(partiel, deja, sha, md)
	if err != nil {
		return err
	}
	defer sortie.Close()
	trop, err := f.telecharger(ctx, m, sortie, deja, sha, md)
	if err != nil {
		return err
	}
	if err := sortie.Close(); err != nil {
		return err
	}
	if trop || hex.EncodeToString(sha.Sum(nil)) != m.SHA512 || hex.EncodeToString(md.Sum(nil)) != m.MD5 {
		if err := os.Rename(partiel, final+extRejete); err != nil {
			return err
		}
		return ErrEmpreinte
	}
	if err := os.Rename(partiel, final); err != nil {
		return err
	}
	return f.retenir(m, nomCache)
}

// reprendre ouvre le .partiel en ajout, après avoir passé ses deja
// premiers octets dans les empreintes ; deja est rendu tel qu'il a été lu.
func (f *Fichiers) reprendre(partiel string, deja int64, sha, md hash.Hash) (*os.File, int64, error) {
	o, err := agentclient.OuvrirFichier(partiel, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(io.MultiWriter(sha, md), io.LimitReader(o, deja))
	if err == nil {
		err = o.Truncate(n)
	}
	if err == nil {
		_, err = o.Seek(n, io.SeekStart)
	}
	if err != nil {
		o.Close()
		return nil, 0, err
	}
	return o, n, nil
}

// telecharger écrit la suite du fichier dans sortie à partir de deja.
// trop dit si le hub a envoyé plus que m.Taille.
func (f *Fichiers) telecharger(ctx context.Context, m agentproto.FichierPreparer, sortie *os.File, deja int64, sha, md hash.Hash) (trop bool, err error) {
	base := f.urlBase()
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/files/%d", strings.TrimRight(base, "/"), m.ID), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+f.jeton)
	if deja > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", deja))
	}
	res, err := f.http.Do(req)
	if err != nil {
		return false, fmt.Errorf("%w : %v", ErrTelechargement, err)
	}
	defer res.Body.Close()
	if agentclient.EstRevoque(res) {
		if f.SurRevoque != nil {
			f.SurRevoque()
		}
		return false, agentclient.ErrRevoque
	}
	switch {
	case res.StatusCode == http.StatusPartialContent && deja > 0:
	case res.StatusCode == http.StatusOK:
		// Reprise refusée : tout recommencer.
		if deja > 0 {
			sha.Reset()
			md.Reset()
			if err := sortie.Truncate(0); err != nil {
				return false, err
			}
			if _, err := sortie.Seek(0, io.SeekStart); err != nil {
				return false, err
			}
			deja = 0
		}
	case res.StatusCode == http.StatusRequestedRangeNotSatisfiable && deja == m.Taille:
		return false, nil
	default:
		return false, fmt.Errorf("%w : réponse %d", ErrTelechargement, res.StatusCode)
	}
	// Un octet de plus que prévu suffit à rejeter le fichier.
	n, err := io.CopyBuffer(io.MultiWriter(sortie, sha, md), io.LimitReader(res.Body, m.Taille-deja+1), make([]byte, tailleTampon))
	if err != nil {
		return false, fmt.Errorf("%w : %v", ErrTelechargement, err)
	}
	if deja+n > m.Taille {
		return true, nil
	}
	if deja+n < m.Taille {
		return false, fmt.Errorf("%w : %d octets sur %d", ErrTelechargement, deja+n, m.Taille)
	}
	return false, sortie.Sync()
}

// retenir inscrit le fichier vérifié dans l'index, servi jusqu'à m.Jusqua.
func (f *Fichiers) retenir(m agentproto.FichierPreparer, nomCache string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.index[m.Nom] = fichierCache{
		FichierLocal: agentproto.FichierLocal{ID: m.ID, Nom: m.Nom, Taille: m.Taille, SHA512: m.SHA512, Jusqua: m.Jusqua},
		MD5:          m.MD5,
		Fichier:      nomCache,
	}
	l := make([]fichierCache, 0, len(f.index))
	for _, c := range f.index {
		l = append(l, c)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Nom < l[j].Nom })
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(f.dossier, fichierIndex), append(b, '\n'))
}

// Servi rend le chemin du fichier nom s'il est servi à cet instant : nom
// valide, vérifié, fenêtre ouverte. Seul point d'entrée de TFTP et HTTP.
func (f *Fichiers) Servi(nom string, maintenant time.Time) (chemin string, ok bool) {
	if !nomServiValide(nom) {
		return "", false
	}
	f.mu.Lock()
	c, connu := f.index[nom]
	f.mu.Unlock()
	if !connu || maintenant.Unix() >= c.Jusqua {
		return "", false
	}
	chemin = filepath.Join(f.dossier, dossierCache, c.Fichier)
	if st, err := os.Lstat(chemin); err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return chemin, true
}

// Liste rend les fichiers du cache, servis ou non, par nom.
func (f *Fichiers) Liste() []agentproto.FichierLocal {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := make([]agentproto.FichierLocal, 0, len(f.index))
	for _, c := range f.index {
		l = append(l, c.FichierLocal)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Nom < l[j].Nom })
	return l
}

// Gerer traite fichier.preparer : la préparation tourne à part (un
// téléchargement peut durer), puis fichier.pret ou fichier.erreur part au
// hub et change est appelé pour qu'un etat suive.
func (f *Fichiers) Gerer(ctx context.Context, m agentproto.Message, envoyer func(agentproto.Message) error, change func()) error {
	var p agentproto.FichierPreparer
	if err := m.Lire(&p); err != nil {
		return err
	}
	go func() {
		var r agentproto.Message
		var err error
		if errP := f.Preparer(ctx, p); errP != nil {
			log.Printf("fichier %d (%q) : %v", p.ID, p.Nom, errP)
			r, err = agentproto.Nouveau(agentproto.TFichierErreur, agentproto.FichierErreur{ID: p.ID, Raison: raisonFichier(errP)})
		} else {
			log.Printf("fichier %d (%q) : prêt, servi jusqu'à %s", p.ID, p.Nom, time.Unix(p.Jusqua, 0).Format(time.RFC3339))
			r, err = agentproto.Nouveau(agentproto.TFichierPret, agentproto.FichierPret{ID: p.ID, Nom: p.Nom})
		}
		if err == nil {
			err = envoyer(r)
		}
		if err != nil {
			log.Printf("fichier %d : réponse au hub : %v", p.ID, err)
		}
		change()
	}()
	return nil
}

// Dépôts TFTP remontés au hub (jalon 6) : un fichier écrit par un
// équipement dans DossierDepots est annoncé une fois (fichier.depose, par
// Annoncer), noté dans fichierDepotsTFTP, puis téléversé par POST
// <urlBase>/depots?origine=tftp jusqu'à une réponse du hub : renommé en
// extEnvoye après un 201, en extRefuse après un refus définitif, puis
// retiré après sa garde (purgerDepots, tftp.go). Rien n'est jamais
// écrasé ; un dépôt en attente n'est jamais retiré.
const (
	fichierDepotsTFTP = "depots-tftp.json" // annoncés, pas encore téléversés
	extEnvoye         = ".envoye"
	extRefuse         = ".refuse"
	extIncomplet      = ".incomplet" // transfert TFTP interrompu (tftp.go)
	// extRetenu : dépôt admis sans adresse connue, en attente de la fin
	// de son exécution (tftp.go, fenetres.Conclure).
	extRetenu = ".retenu"
	// delaiDepotOublie : un dépôt jamais annoncé (agent arrêté entre
	// l'écriture et l'annonce) est repris quand il n'a plus été écrit
	// depuis ce délai, au-delà de tout transfert TFTP en cours.
	delaiDepotOublie = 30 * time.Minute
	periodeRemontee  = time.Minute
)

// errDepotHorsLigne : hub injoignable ou en erreur, dépôt à reprendre.
var errDepotHorsLigne = errors.New("hub injoignable")

// Depose annonce le dépôt TFTP nom (dans DossierDepots), reçu de
// l'adresse origine et attendu par l'exécution execution, puis réveille
// la remontée. Appelée par le serveur TFTP à la fin d'une écriture
// complète.
func (f *Fichiers) Depose(nom, origine, execution string) {
	f.remontee.Lock()
	err := f.annoncerDepot(nom, origine, execution, time.Now())
	f.remontee.Unlock()
	if err != nil {
		log.Printf("dépôt TFTP %q : annonce : %v", nom, err)
	}
	select {
	case f.reveil <- struct{}{}:
	default:
	}
}

// SurveillerDepots remonte les dépôts TFTP en attente à chaque dépôt et
// toutes les periodeRemontee, jusqu'à la fin de ctx.
func (f *Fichiers) SurveillerDepots(ctx context.Context) {
	t := time.NewTicker(periodeRemontee)
	defer t.Stop()
	for {
		f.RemonterDepots(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-f.reveil:
		}
	}
}

// RemonterDepots purge les dépôts que la garde ne retient plus
// (purgerDepots), annonce les dépôts oubliés puis téléverse ceux en
// attente ; s'arrête au premier hub injoignable.
func (f *Fichiers) RemonterDepots(ctx context.Context) {
	f.remontee.Lock()
	defer f.remontee.Unlock()
	purgerDepots(filepath.Join(f.dossier, DossierDepots), time.Now())
	attente, err := f.depotsEnAttente()
	if err != nil {
		log.Printf("dépôts TFTP : %v", err)
		return
	}
	connus := map[string]bool{}
	for _, d := range attente {
		connus[d.Nom] = true
	}
	maintenant := time.Now()
	l, _ := os.ReadDir(filepath.Join(f.dossier, DossierDepots))
	for _, e := range l {
		if connus[e.Name()] || !depotARemonter(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if st, err := e.Info(); err != nil || maintenant.Sub(st.ModTime()) < delaiDepotOublie {
			continue
		}
		if err := f.annoncerDepot(e.Name(), "", "", maintenant); err != nil {
			log.Printf("dépôt TFTP %q : annonce : %v", e.Name(), err)
		}
	}
	if attente, err = f.depotsEnAttente(); err != nil {
		log.Printf("dépôts TFTP : %v", err)
		return
	}
	for _, d := range attente {
		err := f.televerser(ctx, d)
		if errors.Is(err, errDepotHorsLigne) || errors.Is(err, agentclient.ErrRevoque) || ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("dépôt TFTP %q : %v", d.Nom, err)
		}
	}
}

// depotARemonter : ni caché, ni déjà rangé, ni interrompu.
func depotARemonter(nom string) bool {
	return nomServiValide(nom) && !strings.HasPrefix(nom, ".") &&
		!strings.HasSuffix(nom, extEnvoye) && !strings.HasSuffix(nom, extRefuse) && !strings.HasSuffix(nom, extIncomplet) &&
		!strings.HasSuffix(nom, extRetenu)
}

// annoncerDepot envoie fichier.depose pour nom et le note en attente ;
// rien pour un dépôt déjà noté. f.remontee tenu.
func (f *Fichiers) annoncerDepot(nom, origine, execution string, maintenant time.Time) error {
	if !depotARemonter(nom) {
		return ErrNomInvalide
	}
	attente, err := f.depotsEnAttente()
	if err != nil {
		return err
	}
	for _, d := range attente {
		if d.Nom == nom {
			return nil
		}
	}
	fic, err := agentclient.OuvrirFichier(filepath.Join(f.dossier, DossierDepots, nom), os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	somme := sha256.New()
	n, err := io.Copy(somme, fic)
	fic.Close()
	if err != nil {
		return err
	}
	d := agentproto.FichierDepose{Nom: nom, Taille: n, SHA256: hex.EncodeToString(somme.Sum(nil)), Origine: origine, Quand: maintenant.Unix(), Execution: execution}
	if f.Annoncer != nil {
		m, err := agentproto.Nouveau(agentproto.TFichierDepose, d)
		if err == nil {
			err = f.Annoncer(m)
		}
		if err != nil {
			return err
		}
	}
	return f.ecrireDepots(append(attente, d))
}

func (f *Fichiers) depotsEnAttente() ([]agentproto.FichierDepose, error) {
	b, err := agentclient.LireFichier(filepath.Join(f.dossier, fichierDepotsTFTP))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []agentproto.FichierDepose
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s illisible : %w", fichierDepotsTFTP, err)
	}
	return l, nil
}

func (f *Fichiers) ecrireDepots(l []agentproto.FichierDepose) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(f.dossier, fichierDepotsTFTP), append(b, '\n'))
}

// oublierDepot retire nom des dépôts en attente.
func (f *Fichiers) oublierDepot(nom string) error {
	attente, err := f.depotsEnAttente()
	if err != nil {
		return err
	}
	l := attente[:0]
	for _, d := range attente {
		if d.Nom != nom {
			l = append(l, d)
		}
	}
	return f.ecrireDepots(l)
}

// televerser dépose d au hub et le range selon la réponse ; f.remontee
// tenu.
func (f *Fichiers) televerser(ctx context.Context, d agentproto.FichierDepose) error {
	base := f.urlBase()
	if base == "" {
		return errDepotHorsLigne
	}
	if strings.HasPrefix(base, "ws") {
		base = "http" + strings.TrimPrefix(base, "ws")
	}
	chemin := filepath.Join(f.dossier, DossierDepots, d.Nom)
	fic, err := agentclient.OuvrirFichier(chemin, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		// Retiré ou renommé à la main : plus rien à remonter.
		return f.oublierDepot(d.Nom)
	}
	if err != nil {
		return err
	}
	defer fic.Close()
	st, err := fic.Stat()
	if err != nil {
		return err
	}
	q := url.Values{agentproto.ParamOrigineDepot: {agentproto.OrigineDepotTFTP}}
	if d.Execution != "" {
		q.Set(agentproto.ParamExecutionDepot, d.Execution)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/depots?"+q.Encode(), io.NopCloser(fic))
	if err != nil {
		return err
	}
	req.ContentLength = st.Size()
	req.Header.Set("Authorization", "Bearer "+f.jeton)
	req.Header.Set(agentproto.EnteteNom, url.PathEscape(d.Nom))
	req.Header.Set(agentproto.EnteteSHA256, d.SHA256)
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := f.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w : %v", errDepotHorsLigne, err)
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	if agentclient.EstRevoque(res) {
		if f.SurRevoque != nil {
			f.SurRevoque()
		}
		return agentclient.ErrRevoque
	}
	switch {
	case res.StatusCode == http.StatusCreated:
		if err := renommerLibre(chemin, extEnvoye); err != nil {
			return err
		}
		return f.oublierDepot(d.Nom)
	case res.StatusCode >= 500:
		return fmt.Errorf("%w : réponse %d", errDepotHorsLigne, res.StatusCode)
	}
	// 400, 401, 413 : recommencer ne changerait rien.
	if err := renommerLibre(chemin, extRefuse); err != nil {
		return err
	}
	if err := f.oublierDepot(d.Nom); err != nil {
		return err
	}
	return fmt.Errorf("refusé par le hub (réponse %d)", res.StatusCode)
}

// renommerLibre renomme chemin en chemin+ext, ou chemin.<n>+ext si le
// nom est pris : jamais par-dessus un fichier existant.
func renommerLibre(chemin, ext string) error {
	for i := 0; i < 1000; i++ {
		cible := chemin + ext
		if i > 0 {
			cible = fmt.Sprintf("%s.%d%s", chemin, i, ext)
		}
		if _, err := os.Lstat(cible); errors.Is(err, fs.ErrNotExist) {
			return os.Rename(chemin, cible)
		}
	}
	return fmt.Errorf("%s : trop de fichiers du même nom", filepath.Base(chemin))
}

// raisonFichier rend la raison envoyée dans fichier.erreur.
func raisonFichier(err error) string {
	for _, r := range []error{ErrPlaceInsuffisante, ErrEmpreinte, ErrTelechargement, ErrNomInvalide} {
		if errors.Is(err, r) {
			return r.Error()
		}
	}
	return err.Error()
}
