package boitiers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Durée de validité d'un code d'appairage.
const dureeCode = 24 * time.Hour

// alphabetCode : 32 signes, sans 0, O, 1 ni I.
const alphabetCode = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var (
	// ErrNomPris : un boîtier, ou un code en attente, porte déjà ce nom.
	ErrNomPris = errors.New("boitiers: nom déjà pris")
	// ErrNomVide : le nom est obligatoire.
	ErrNomVide = errors.New("boitiers: nom obligatoire")
	// ErrSiteInconnu : le site choisi n'existe pas.
	ErrSiteInconnu = errors.New("boitiers: site inconnu")
)

// messageErreur rend le texte affiché pour une erreur de saisie, dans la
// langue de ctx.
func messageErreur(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, ErrNomPris):
		return i18n.TC(ctx, "devices.error.name_taken")
	case errors.Is(err, ErrNomVide):
		return i18n.TC(ctx, "devices.error.name_required")
	case errors.Is(err, ErrSiteInconnu):
		return i18n.TC(ctx, "devices.error.unknown_site")
	}
	return i18n.TC(ctx, "ui.error.internal")
}

// CreerCodeAppairage enregistre un code d'appairage pour un futur boîtier
// nommé nom, rattaché à siteID (nil : le site par défaut), et rend le code
// en clair (XXXX-XXXX) et son expiration. Seul son hash est conservé.
func CreerCodeAppairage(ctx context.Context, d *app.Deps, nom string, siteID *int64, parID int64) (clair string, expire time.Time, err error) {
	nom = strings.TrimSpace(nom)
	if nom == "" {
		return "", time.Time{}, ErrNomVide
	}
	maintenant := time.Now()
	expire = maintenant.Add(dureeCode)
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	defer tx.Rollback()
	var pris bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM boitiers WHERE nom = ?)
		OR EXISTS (SELECT 1 FROM codes_appairage WHERE nom = ? AND utilise_le IS NULL AND expire_le > ?)`,
		nom, nom, maintenant.Unix()).Scan(&pris)
	if err != nil {
		return "", time.Time{}, err
	}
	if pris {
		return "", time.Time{}, ErrNomPris
	}
	if siteID == nil {
		if id, err := store.SiteParDefaut(ctx, tx); err == nil {
			siteID = &id
		} else if !errors.Is(err, sql.ErrNoRows) {
			return "", time.Time{}, err
		}
	} else {
		var existe bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sites WHERE id = ?)`, *siteID).Scan(&existe); err != nil {
			return "", time.Time{}, err
		}
		if !existe {
			return "", time.Time{}, ErrSiteInconnu
		}
	}
	clair = genererCode()
	if _, err := tx.ExecContext(ctx, `INSERT INTO codes_appairage (code_hash, nom, site_id, cree_par, cree_le, expire_le) VALUES (?, ?, ?, ?, ?, ?)`,
		store.HashJeton(agentproto.NormaliserCode(clair)), nom, siteID, parID, maintenant.Unix(), expire.Unix()); err != nil {
		return "", time.Time{}, err
	}
	var acteur string
	if err := tx.QueryRowContext(ctx, `SELECT nom FROM utilisateurs WHERE id = ?`, parID).Scan(&acteur); err != nil {
		return "", time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", time.Time{}, err
	}
	if err := journal.Ecrire(ctx, d.DB, &parID, acteur, nil, "devices.audit.pairing_code_created", nom); err != nil {
		log.Printf("boitiers: journal : %v", err)
	}
	return clair, expire, nil
}

// genererCode tire 8 signes de alphabetCode (32 signes : un octet & 31
// est uniforme).
func genererCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabetCode[b[i]&31]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// ajout est la donnée du gabarit ajouter.
type ajout struct {
	Nom      string
	SiteID   int64 // présélectionné : le site par défaut
	Sites    []site
	Code     string // affiché une seule fois, juste après la génération
	Expire   time.Time
	Commande string
	Codes    []codeAttente
}

type codeAttente struct {
	Nom, Site string
	Expire    int64
	BoitierID sql.NullInt64 // renseigné une fois le code utilisé
}

func pageAjouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherAjout(w, r, d, ajout{}, "")
}

func ajouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	a := ajout{Nom: strings.TrimSpace(r.PostFormValue("nom"))}
	// Sans site choisi : le site par défaut (CreerCodeAppairage).
	var siteID *int64
	if r.PostFormValue("site_id") != "" {
		var ok bool
		var err error
		siteID, _, ok, err = lireSite(r, d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if !ok {
			afficherAjout(w, r, d, a, messageErreur(r.Context(), ErrSiteInconnu))
			return
		}
		a.SiteID = *siteID
	}
	u := app.UtilisateurDe(r.Context())
	var err error
	a.Code, a.Expire, err = CreerCodeAppairage(r.Context(), d, a.Nom, siteID, u.ID)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) || errors.Is(err, ErrSiteInconnu) {
		afficherAjout(w, r, d, a, messageErreur(r.Context(), err))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// L'adresse publique (RELAIS_PUBLIC_URL) d'abord : derrière un proxy,
	// l'hôte de la requête peut être l'adresse interne du hub.
	hub := d.Cfg.URLPublique
	if hub == "" {
		hub = urlHub(r, d.Cfg.ProxiesFiables)
	}
	a.Commande = "relais-agent appairer --hub " + hub
	if strings.HasPrefix(hub, "http://") {
		// Banc d'essai : sans l'option, l'agent refuse un hub en clair.
		a.Commande += " --insecure-http"
	}
	a.Commande += " --code " + a.Code
	a.Nom, a.SiteID = "", 0
	afficherAjout(w, r, d, a, "")
}

func afficherAjout(w http.ResponseWriter, r *http.Request, d *app.Deps, a ajout, message string) {
	var err error
	if a.Sites, err = listerSites(r, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if a.SiteID == 0 {
		for _, s := range a.Sites {
			if s.ParDefaut {
				a.SiteID = s.ID
			}
		}
	}
	maintenant := time.Now().Unix()
	rows, err := d.DB.QueryContext(r.Context(), `SELECT c.nom, IFNULL(s.nom, ''), c.expire_le, c.boitier_id
		FROM codes_appairage c LEFT JOIN sites s ON s.id = c.site_id
		WHERE (c.utilise_le IS NULL AND c.expire_le > ?) OR c.utilise_le > ?
		ORDER BY c.cree_le DESC`, maintenant, maintenant-int64(dureeCode/time.Second))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var c codeAttente
		if err := rows.Scan(&c.Nom, &c.Site, &c.Expire, &c.BoitierID); err != nil {
			erreurInterne(w, r, err)
			return
		}
		a.Codes = append(a.Codes, c)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "ajouter", ui.Page{Titre: i18n.TC(r.Context(), "devices.add.title"), Nav: "boitiers", Donnees: a, Message: message})
}

// urlHub rend l'URL du hub telle que vue par le navigateur, pour la
// commande à taper sur le boîtier quand RELAIS_PUBLIC_URL n'est pas définie. X-Forwarded-Proto n'est lu que si la
// requête vient d'un proxy de fiables (RELAIS_TRUSTED_PROXIES).
func urlHub(r *http.Request, fiables []netip.Prefix) string {
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	if app.DepuisProxyFiable(r, fiables) {
		if p, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ","); p != "" {
			proto = strings.ToLower(strings.TrimSpace(p))
		}
	}
	return proto + "://" + r.Host
}
