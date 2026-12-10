package configs

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/invite"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// tailleMax bounds a configuration (an IOS running-config fits in a few
// hundred KiB); replaced by the tests.
var tailleMax int64 = 8 << 20

// Refusals of Deposer.
var (
	ErrType       = errors.New("configs: type de dépôt inconnu")
	ErrTropGrosse = errors.New("configs: configuration trop grosse")
	ErrExecution  = errors.New("configs: exécution d'un autre boîtier ou inconnue du hub")
)

// maintenant gives a drop's time; replaced by the tests.
var maintenant = time.Now

// nomParDefaut names the file of a configuration without a usable host
// name.
const nomParDefaut = "config"

// doublonsMax bounds the suffix attempts (-2, -3…) of a name already
// taken.
const doublonsMax = 100

var motifHote = regexp.MustCompile(`(?m)^hostname[ \t]+(\S{1,255})[ \t\r]*$`)

// nomHote returns the hostname declared in the configuration ("": none).
// It comes from the file: only use it after invite.Propre.
func nomHote(c []byte) string {
	if m := motifHote.FindSubmatch(c); m != nil {
		return string(m[1])
	}
	return ""
}

// typeDuNom guesses a TFTP drop's type from its name.
func typeDuNom(nom string) string {
	n := strings.ToLower(nom)
	switch {
	case strings.Contains(n, "startup"):
		return agentproto.TypeDepotStartup
	case strings.Contains(n, "run"), strings.Contains(n, "confg"), strings.Contains(n, "config"), strings.HasSuffix(n, ".cfg"):
		return agentproto.TypeDepotRunning
	}
	return agentproto.TypeDepotAutre
}

// nomFichier returns "<host>_<YYYY-MM-DD>_<HHMM><suffix>.cfg": startup
// suffixed "-startup", other "-autre" (running: nothing), then the given
// duplicate suffix ("-2"…).
func nomFichier(hote string, quand time.Time, typ, doublon string) string {
	suffixe := ""
	if typ != agentproto.TypeDepotRunning {
		suffixe = "-" + typ
	}
	return hote + "_" + quand.Format("2006-01-02_1504") + suffixe + doublon + ".cfg"
}

// deposer keeps the configuration as a site file (see Deposer); tftp:
// arrived over TFTP (HandlerTFTP), execID then being the execution that
// was waiting for it, or "" (older agent).
func deposer(ctx context.Context, d *app.Deps, boitierID int64, execID, nom, typ string, r io.Reader, tftp bool) (int64, error) {
	if (execID == "" || tftp) && typ == "" {
		typ = typeDuNom(nom)
	}
	if !agentproto.TypeDepotValide(typ) {
		return 0, ErrType
	}
	contenu, err := io.ReadAll(io.LimitReader(r, tailleMax+1))
	if err != nil {
		return 0, err
	}
	if int64(len(contenu)) > tailleMax {
		return 0, ErrTropGrosse
	}

	var nomBoitier string
	var site sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT nom, site_id FROM boitiers WHERE id = ?`, boitierID).Scan(&nomBoitier, &site); err != nil {
		return 0, err
	}
	var connexion string
	if execID != "" {
		var boitier int64
		var siteExec sql.NullInt64
		err := d.DB.QueryRowContext(ctx, `SELECT boitier_id, site_id, IFNULL(connexion, '') FROM executions WHERE id = ?`, execID).
			Scan(&boitier, &siteExec, &connexion)
		switch {
		case errors.Is(err, sql.ErrNoRows) && strings.HasPrefix(execID, "h-"):
			// A hub execution is known from its start: refused as in
			// executions.HandlerDepots.
			return 0, ErrExecution
		case errors.Is(err, sql.ErrNoRows): // local execution not yet known: the box's site
		case err != nil:
			return 0, err
		case boitier != boitierID:
			return 0, ErrExecution
		default:
			site = siteExec
		}
	}

	hote, lu := invite.Propre(nomHote(contenu))
	if lu && connexion != "" {
		if err := connexions.NoterNomLu(ctx, d, boitierID, connexion, hote); err != nil && !errors.Is(err, connexions.ErrInconnue) {
			log.Printf("configs: nom lu de %s sur le boîtier %d : %v", connexion, boitierID, err)
		}
	}
	if !lu {
		hote = nomDeConnexion(ctx, d, boitierID, connexion)
	}

	// Filing: the site's Configurations folder; without a site, an execution
	// keeps its drop (nothing filed), a TFTP drop goes to the folder of the
	// configurations without a site.
	var dossierID int64
	switch {
	case site.Valid:
		dossierID, err = bibliotheque.DossierSensibleDuSite(ctx, d, site.Int64, bibliotheque.DossierConfigurations)
	case execID != "" && !tftp:
		return 0, nil
	default:
		dossierID, err = bibliotheque.DossierResultatsSensible(ctx, d)
	}
	if err != nil {
		return 0, err
	}
	quand := maintenant().In(reglages.Fuseau(ctx, d))
	var fichierID int64
	var fichier string
	for i := 1; i <= doublonsMax; i++ {
		doublon := ""
		if i > 1 {
			doublon = "-" + strconv.Itoa(i)
		}
		fichier = nomFichier(hote, quand, typ, doublon)
		if tftp && execID == "" {
			// TFTP drop from an agent without windows: nothing was waiting for it.
			fichierID, err = bibliotheque.AjouterDepotReseau(ctx, d, dossierID, fichier, bytes.NewReader(contenu))
		} else {
			fichierID, err = bibliotheque.AjouterFichier(ctx, d, dossierID, fichier, bytes.NewReader(contenu), 0)
		}
		if !bibliotheque.EstDoublon(err) {
			break
		}
	}
	if err != nil {
		return 0, err
	}
	if err := journal.Ecrire(ctx, d.DB, nil, nomBoitier, &boitierID, "configs.audit.received", fichier+" ("+typ+")"); err != nil {
		log.Printf("configs: journal : %v", err)
	}
	return fichierID, nil
}

// nomDeConnexion returns the displayed name of the execution's connection
// if it is a clean host name, otherwise nomParDefaut.
func nomDeConnexion(ctx context.Context, d *app.Deps, boitierID int64, valeur string) string {
	if valeur == "" {
		return nomParDefaut
	}
	l, err := connexions.Liste(ctx, d, boitierID)
	if err != nil {
		log.Printf("configs: connexions du boîtier %d : %v", boitierID, err)
		return nomParDefaut
	}
	for _, c := range l {
		if c.Valeur == valeur {
			if nom, ok := invite.Propre(c.Nom); ok {
				return nom
			}
			break
		}
	}
	return nomParDefaut
}
