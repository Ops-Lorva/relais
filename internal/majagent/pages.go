package majagent

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html/template"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// codeErreur rend le code HTTP et la clé i18n d'une erreur ; ok faux pour
// une erreur interne.
func codeErreur(err error) (int, string, bool) {
	for _, e := range []struct {
		err  error
		code int
		cle  string
	}{
		{ErrSommes, http.StatusBadRequest, "majagent.error.sums"},
		{ErrPaquet, http.StatusBadRequest, "majagent.error.package"},
		{ErrPaquetExiste, http.StatusConflict, "majagent.error.exists"},
		{ErrNonSigne, http.StatusBadRequest, "majagent.error.unsigned"},
		{ErrHorsLigne, http.StatusConflict, "majagent.error.offline"},
		{ErrAgentAncien, http.StatusConflict, "majagent.error.agent_ancien"},
		{ErrArchInconnue, http.StatusConflict, "majagent.error.arch_inconnue"},
		{ErrSansPaquet, http.StatusConflict, "majagent.error.sans_paquet"},
		{ErrPlusRecent, http.StatusConflict, "majagent.error.plus_recent"},
		{ErrIntrouvable, http.StatusNotFound, "majagent.error.not_found"},
		{ErrGitHub, http.StatusBadGateway, "majagent.error.github"},
		{publication.ErrPhrase, http.StatusForbidden, "majagent.error.passphrase"},
		{publication.ErrSignature, http.StatusBadRequest, "majagent.error.signature"},
		{publication.ErrHorsLigne, http.StatusBadRequest, "majagent.error.signature"},
		{publication.ErrPasDeCle, http.StatusConflict, "majagent.error.no_key"},
	} {
		if errors.Is(err, e.err) {
			return e.code, e.cle, true
		}
	}
	return 0, "", false
}

// versionVue est une version gardée par le hub, avec ses paquets.
type versionVue struct {
	Version string
	Paquets []Paquet
	// ASigner : paquets non signés, avec leur charge (clé hors ligne).
	ASigner []Paquet
	Signee  bool // au moins un paquet signé : déployable
}

// releaseVue est une Release du dépôt public.
type releaseVue struct {
	Release
	Gardee bool // tous ses paquets sont sur le hub
}

// deploiementVue est le dernier déploiement.
type deploiementVue struct {
	ID                                int64
	Version, Politique, LancePar      string
	LanceLe, ArreteLe, FiniLe, Repris int64
}

// EnCours dit si le déploiement avance encore.
func (d deploiementVue) EnCours() bool { return d.FiniLe == 0 && d.ArreteLe == 0 }

// boitierVue est un boîtier du parc et son état dans le dernier
// déploiement (Etat vide : non visé, ou issue périmée : issuePerimee).
type boitierVue struct {
	ID                       int64
	Nom, Site, Version, Arch string
	EnLigne                  bool
	Etat, Raison             string
	MajLe                    int64
}

// RaisonHub dit si la raison est un code du hub, à traduire.
func (b boitierVue) RaisonHub() bool {
	return slices.Contains([]string{RaisonAgentAncien, RaisonArchInconnue, RaisonSansPaquet, RaisonSansReponse, RaisonPlusRecent, RaisonRetrogradation}, b.Raison)
}

// Relancable dit si l'admin peut envoyer la mise à jour à ce boîtier.
func (b boitierVue) Relancable() bool {
	return b.EnLigne && (b.Etat == EtatAttente || echec(b.Etat))
}

// donneesAgent est la donnée de la page Versions (agent.html).
type donneesAgent struct {
	Cle          *publication.Cle
	Releases     []releaseVue
	ErreurGitHub bool
	Versions     []versionVue
}

// boitierCarte est une ligne de la carte Agent : le boîtier, sa version,
// les réglages reçus.
type boitierCarte struct {
	boitierVue
	Cible    string // version visée, si le boîtier est en retard
	Reglages reglages.EtatReglages
}

// donneesCarte est la donnée de la carte Agent de Réglages › Boîtiers.
type donneesCarte struct {
	Politique   string
	Cible       string // dernière version signée sur le hub
	Deploiement *deploiementVue
	Boitiers    []boitierCarte
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	logf("%s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

func pageVersions(w http.ResponseWriter, r *http.Request, s *service) {
	afficher(w, r, s, http.StatusOK, "")
}

// refus réaffiche la page Versions avec l'erreur, sans rien de saisi.
func refus(w http.ResponseWriter, r *http.Request, s *service, err error) {
	code, cle, ok := codeErreur(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	afficher(w, r, s, code, i18n.TC(r.Context(), cle))
}

// refusBoitiers réaffiche Réglages › Boîtiers avec l'erreur : refus d'une
// action de déploiement, lancée depuis la carte Agent.
func refusBoitiers(w http.ResponseWriter, r *http.Request, s *service, err error) {
	code, cle, ok := codeErreur(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	reglages.AfficherBoitiers(w, r, s.d, code, i18n.TC(r.Context(), cle))
}

func afficher(w http.ResponseWriter, r *http.Request, s *service, code int, message string) {
	ctx := r.Context()
	f, err := s.donnees(ctx)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "agent", ui.Page{Code: code, Titre: i18n.TC(ctx, "majagent.versions.page"), Nav: "reglages",
		Donnees: f, Message: message})
}

// carte rend la carte Agent de Réglages › Boîtiers (reglages.CarteAgent).
func carte(r *http.Request, d *app.Deps) (template.HTML, error) {
	f, err := demarrer(d).donneesCarte(r.Context())
	if err != nil {
		return "", err
	}
	return ui.Fragment(r, gabarits, "carte", "carte-agent", f)
}

func (s *service) donnees(ctx context.Context) (donneesAgent, error) {
	var f donneesAgent
	if c, err := publication.CleActive(ctx, s.d); err == nil {
		f.Cle = &c
	} else if !errors.Is(err, publication.ErrPasDeCle) {
		return f, err
	}
	var gardes map[string]bool
	var err error
	if f.Versions, gardes, err = versionsDuHub(ctx, s.d); err != nil {
		return f, err
	}
	releases, err := s.releasesEnCache(ctx)
	f.ErreurGitHub = err != nil
	for _, rel := range releases {
		v := releaseVue{Release: rel, Gardee: len(rel.Debs) > 0}
		for a := range rel.Debs {
			v.Gardee = v.Gardee && gardes[rel.Version+"_"+a]
		}
		f.Releases = append(f.Releases, v)
	}
	return f, nil
}

// versionsDuHub rend les versions gardées par le hub, la plus récente
// d'abord, et l'ensemble « version_arch » des paquets gardés.
func versionsDuHub(ctx context.Context, d *app.Deps) ([]versionVue, map[string]bool, error) {
	ps, err := Paquets(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	var l []versionVue
	gardes := map[string]bool{}
	for _, p := range ps {
		gardes[p.Version+"_"+p.Arch] = true
		if n := len(l); n == 0 || l[n-1].Version != p.Version {
			l = append(l, versionVue{Version: p.Version})
		}
		v := &l[len(l)-1]
		v.Paquets = append(v.Paquets, p)
		if p.Signe() {
			v.Signee = true
		} else {
			v.ASigner = append(v.ASigner, p)
		}
	}
	return l, gardes, nil
}

func (s *service) donneesCarte(ctx context.Context) (donneesCarte, error) {
	var f donneesCarte
	var err error
	if f.Politique, err = reglages.Politique(ctx, s.d); err != nil {
		return f, err
	}
	versions, _, err := versionsDuHub(ctx, s.d)
	if err != nil {
		return f, err
	}
	for _, v := range versions {
		if v.Signee {
			f.Cible = v.Version
			break
		}
	}
	etats, err := reglages.EtatsReglages(ctx, s.d)
	if err != nil {
		return f, err
	}
	var dep deploiementVue
	err = s.d.DB.QueryRowContext(ctx, `SELECT d.id, d.version, d.politique, IFNULL(u.nom, ''), IFNULL(d.lance_le, 0), IFNULL(d.arrete_le, 0),
		IFNULL(d.fini_le, 0), IFNULL(d.repris_le, 0) FROM deploiements d LEFT JOIN utilisateurs u ON u.id = d.lance_par ORDER BY d.id DESC LIMIT 1`).
		Scan(&dep.ID, &dep.Version, &dep.Politique, &dep.LancePar, &dep.LanceLe, &dep.ArreteLe, &dep.FiniLe, &dep.Repris)
	switch {
	case err == nil:
		f.Deploiement = &dep
	case !errors.Is(err, sql.ErrNoRows):
		return f, err
	}
	rows, err := s.d.DB.QueryContext(ctx, `SELECT b.id, IFNULL(b.nom, ''), IFNULL(s.nom, ''), IFNULL(b.version_agent, ''), IFNULL(b.arch, ''),
		IFNULL(r.etat, ''), IFNULL(r.raison, ''), IFNULL(r.maj_le, 0)
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
		LEFT JOIN deploiement_boitiers r ON r.boitier_id = b.id AND r.deploiement_id = ?
		WHERE b.revoque_le IS NULL ORDER BY b.nom, b.id`, dep.ID)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var b boitierCarte
		if err := rows.Scan(&b.ID, &b.Nom, &b.Site, &b.Version, &b.Arch, &b.Etat, &b.Raison, &b.MajLe); err != nil {
			return f, err
		}
		b.EnLigne = s.d.Agents.EnLigne(b.ID)
		if issuePerimee(b.Etat, b.Raison, b.Version, dep.Version) {
			b.Etat, b.Raison = "", ""
		}
		if f.Cible != "" && b.Version != "" && comparerVersions(b.Version, f.Cible) < 0 {
			b.Cible = f.Cible
		}
		b.Reglages = etats[b.ID]
		f.Boitiers = append(f.Boitiers, b)
	}
	return f, rows.Err()
}

// issuePerimee dit si l'issue d'un boîtier dans le déploiement vers
// version ne décrit plus le boîtier, qui rapporte agent : un succès quand
// il tourne une version plus récente, un échec ou un écart quand il tourne
// la version visée ou plus récente (mis à jour hors déploiement, par APT).
// Un écart ou un refus qui dit justement « plus récent » reste vrai ; un
// envoi en cours est suivi par le déploiement.
func issuePerimee(etat, raison, agent, version string) bool {
	if agent == "" || raison == RaisonPlusRecent || raison == RaisonRetrogradation {
		return false
	}
	c := comparerVersions(strings.TrimPrefix(agent, "v"), version)
	switch {
	case etat == agentproto.MajOK:
		return c > 0
	case echec(etat) || etat == EtatIgnore:
		return c >= 0
	}
	return false
}

func recupererHTTP(w http.ResponseWriter, r *http.Request, s *service) {
	ctx := r.Context()
	if _, err := importerRelease(ctx, s.d, app.UtilisateurDe(ctx), r.PostFormValue("version")); err != nil {
		refus(w, r, s, err)
		return
	}
	http.Redirect(w, r, "/settings/devices/versions", http.StatusSeeOther)
}

func televerserHTTP(w http.ResponseWriter, r *http.Request, s *service) {
	ctx := r.Context()
	// Lecture en mémoire, bornée : ni fichier temporaire, ni /tmp.
	r.Body = http.MaxBytesReader(w, r.Body, tailleMaxPaquet+64<<10)
	mr, err := r.MultipartReader()
	if err != nil {
		refus(w, r, s, ErrPaquet)
		return
	}
	var nom string
	var deb []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			refus(w, r, s, ErrPaquet)
			return
		}
		if part.FormName() != "paquet" {
			continue
		}
		var b bytes.Buffer
		n, err := io.Copy(&b, io.LimitReader(part, tailleMaxPaquet+1))
		if err != nil || n > tailleMaxPaquet {
			refus(w, r, s, ErrPaquet)
			return
		}
		nom, deb = part.FileName(), b.Bytes()
		break
	}
	version, arch, err := lireNom(nom)
	if err == nil {
		var p Paquet
		if p, err = ajouterPaquet(ctx, s.d, app.UtilisateurDe(ctx), version, arch, OrigineTeleverse, deb); err == nil {
			journaliser(ctx, s.d, app.UtilisateurDe(ctx), nil, "majagent.audit.uploaded", p.Version+" "+p.Arch+" · "+p.SHA256)
		}
	}
	if err != nil {
		refus(w, r, s, err)
		return
	}
	http.Redirect(w, r, "/settings/devices/versions", http.StatusSeeOther)
}

func signerHTTP(w http.ResponseWriter, r *http.Request, s *service) {
	ctx := r.Context()
	collees := map[string]string{}
	for _, a := range Archs {
		if v := r.PostFormValue("signature_" + a); v != "" {
			collees[a] = v
		}
	}
	if err := signerVersion(ctx, s.d, app.UtilisateurDe(ctx), r.PostFormValue("version"), r.PostFormValue("phrase"), collees); err != nil {
		refus(w, r, s, err)
		return
	}
	http.Redirect(w, r, "/settings/devices/versions", http.StatusSeeOther)
}

func lancerHTTP(w http.ResponseWriter, r *http.Request, s *service) {
	ctx := r.Context()
	if _, err := s.lancer(ctx, app.UtilisateurDe(ctx), r.PostFormValue("version")); err != nil {
		refusBoitiers(w, r, s, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}

func idChemin(r *http.Request, nom string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(nom), 10, 64)
	return id, err == nil
}

// action applique f au déploiement du chemin et revient à la page.
func action(w http.ResponseWriter, r *http.Request, s *service, f func(ctx context.Context, u *app.Utilisateur, id int64) error) {
	id, ok := idChemin(r, "id")
	if !ok {
		refusBoitiers(w, r, s, ErrIntrouvable)
		return
	}
	ctx := r.Context()
	if err := f(ctx, app.UtilisateurDe(ctx), id); err != nil {
		refusBoitiers(w, r, s, err)
		return
	}
	http.Redirect(w, r, "/settings/devices", http.StatusSeeOther)
}

func reprendreHTTP(w http.ResponseWriter, r *http.Request, s *service) { action(w, r, s, s.reprendre) }

func arreterHTTP(w http.ResponseWriter, r *http.Request, s *service) { action(w, r, s, s.arreter) }

func mettreAJourHTTP(w http.ResponseWriter, r *http.Request, s *service) {
	boitier, ok := idChemin(r, "boitier")
	if !ok {
		refusBoitiers(w, r, s, ErrIntrouvable)
		return
	}
	action(w, r, s, func(ctx context.Context, u *app.Utilisateur, id int64) error {
		return s.mettreAJour(ctx, u, id, boitier)
	})
}
