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

// Validity period of a pairing code.
const dureeCode = 24 * time.Hour

// alphabetCode: 32 signs, without 0, O, 1 or I.
const alphabetCode = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var (
	// ErrNomPris: a box, or a pending code, already carries this name.
	ErrNomPris = errors.New("boitiers: nom déjà pris")
	// ErrNomVide: the name is mandatory.
	ErrNomVide = errors.New("boitiers: nom obligatoire")
	// ErrSiteInconnu: the chosen site does not exist.
	ErrSiteInconnu = errors.New("boitiers: site inconnu")
	// ErrUnknownMode: the agent mode is neither a box ("") nor lite.
	ErrUnknownMode = errors.New("boitiers: unknown agent mode")
)

// messageErreur returns the text displayed for an input error, in ctx's
// language.
func messageErreur(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, ErrNomPris):
		return i18n.TC(ctx, "devices.error.name_taken")
	case errors.Is(err, ErrNomVide):
		return i18n.TC(ctx, "devices.error.name_required")
	case errors.Is(err, ErrSiteInconnu):
		return i18n.TC(ctx, "devices.error.unknown_site")
	case errors.Is(err, ErrUnknownMode):
		return i18n.TC(ctx, "devices.error.unknown_mode")
	}
	return i18n.TC(ctx, "ui.error.internal")
}

// CreerCodeAppairage records a pairing code for a future box named nom,
// attached to siteID (nil: the default site), and returns the code in
// clear (XXXX-XXXX) and its expiry. Only its hash is kept.
func CreerCodeAppairage(ctx context.Context, d *app.Deps, nom string, siteID *int64, parID int64) (clair string, expire time.Time, err error) {
	return CreatePairingCode(ctx, d, nom, siteID, parID, "")
}

// CreatePairingCode is CreerCodeAppairage for an agent of the given mode:
// "" (a box) or agentproto.ModeLite; the gateway refuses the code to an
// agent of the other mode.
func CreatePairingCode(ctx context.Context, d *app.Deps, nom string, siteID *int64, parID int64, mode string) (clair string, expire time.Time, err error) {
	nom = strings.TrimSpace(nom)
	if nom == "" {
		return "", time.Time{}, ErrNomVide
	}
	if mode != "" && mode != agentproto.ModeLite {
		return "", time.Time{}, ErrUnknownMode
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO codes_appairage (code_hash, nom, site_id, cree_par, cree_le, expire_le, mode) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		store.HashJeton(agentproto.NormaliserCode(clair)), nom, siteID, parID, maintenant.Unix(), expire.Unix(), mode); err != nil {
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

// genererCode draws 8 signs from alphabetCode (32 signs: a byte & 31 is
// uniform).
func genererCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabetCode[b[i]&31]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

// ajout is the data of the ajouter template.
type ajout struct {
	Nom      string
	Mode     string // "" (box) or agentproto.ModeLite
	SiteID   int64  // preselected: the default site
	Sites    []site
	Code     string // displayed only once, right after generation
	Expire   time.Time
	Commande string
	Codes    []codeAttente
}

type codeAttente struct {
	Nom, Site string
	Lite      bool
	Expire    int64
	BoitierID sql.NullInt64 // filled in once the code is used
}

func pageAjouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherAjout(w, r, d, ajout{}, "")
}

func ajouter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	a := ajout{Nom: strings.TrimSpace(r.PostFormValue("nom")), Mode: r.PostFormValue("mode")}
	// Without a chosen site: the default site (CreerCodeAppairage).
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
	a.Code, a.Expire, err = CreatePairingCode(r.Context(), d, a.Nom, siteID, u.ID, a.Mode)
	if errors.Is(err, ErrNomPris) || errors.Is(err, ErrNomVide) || errors.Is(err, ErrSiteInconnu) || errors.Is(err, ErrUnknownMode) {
		afficherAjout(w, r, d, a, messageErreur(r.Context(), err))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// The public address (RELAIS_PUBLIC_URL) first: behind a proxy, the
	// request's host can be the hub's internal address.
	hub := d.Cfg.URLPublique
	if hub == "" {
		hub = urlHub(r, d.Cfg.ProxiesFiables)
	}
	insecure := ""
	if strings.HasPrefix(hub, "http://") {
		// Test bench: without the option, the agent refuses a hub in clear.
		insecure = " --insecure-http"
	}
	if a.Mode == agentproto.ModeLite {
		// The code reaches install-lite.sh through the environment, never
		// on a command line that ps shows.
		a.Commande = "sudo RELAIS_PAIRING_CODE=" + a.Code + " sh install-lite.sh --hub " + hub + insecure
	} else {
		a.Commande = "relais-agent appairer --hub " + hub + insecure + " --code " + a.Code
	}
	a.Nom, a.SiteID, a.Mode = "", 0, ""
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
	rows, err := d.DB.QueryContext(r.Context(), `SELECT c.nom, IFNULL(s.nom, ''), c.expire_le, c.boitier_id, c.mode = ?
		FROM codes_appairage c LEFT JOIN sites s ON s.id = c.site_id
		WHERE (c.utilise_le IS NULL AND c.expire_le > ?) OR c.utilise_le > ?
		ORDER BY c.cree_le DESC`, agentproto.ModeLite, maintenant, maintenant-int64(dureeCode/time.Second))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var c codeAttente
		if err := rows.Scan(&c.Nom, &c.Site, &c.Expire, &c.BoitierID, &c.Lite); err != nil {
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

// urlHub returns the hub's URL as seen by the browser, for the command to
// type on the box when RELAIS_PUBLIC_URL is not set. X-Forwarded-Proto is
// only read if the request comes from a trusted proxy
// (RELAIS_TRUSTED_PROXIES).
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
