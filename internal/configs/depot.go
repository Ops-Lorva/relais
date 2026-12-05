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

// tailleMax borne une configuration (une running-config IOS tient en
// quelques centaines de Kio) ; remplacée par les tests.
var tailleMax int64 = 8 << 20

// Refus de Deposer.
var (
	ErrType       = errors.New("configs: type de dépôt inconnu")
	ErrTropGrosse = errors.New("configs: configuration trop grosse")
	ErrExecution  = errors.New("configs: exécution d'un autre boîtier ou inconnue du hub")
)

// maintenant donne l'heure d'un dépôt ; remplacée par les tests.
var maintenant = time.Now

// nomParDefaut nomme le fichier d'une configuration sans nom d'hôte
// utilisable.
const nomParDefaut = "config"

// doublonsMax borne les essais de suffixe (-2, -3…) d'un nom déjà pris.
const doublonsMax = 100

var motifHote = regexp.MustCompile(`(?m)^hostname[ \t]+(\S{1,255})[ \t\r]*$`)

// nomHote rend le hostname déclaré dans la configuration ("" : aucun).
// Il vient du fichier : ne s'en servir qu'après invite.Propre.
func nomHote(c []byte) string {
	if m := motifHote.FindSubmatch(c); m != nil {
		return string(m[1])
	}
	return ""
}

// typeDuNom devine le type d'un dépôt TFTP d'après son nom.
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

// nomFichier rend « <hôte>_<AAAA-MM-JJ>_<HHMM><suffixe>.cfg » : startup
// suffixé « -startup », autre « -autre » (running : rien), puis le
// suffixe de doublon donné (« -2 »…).
func nomFichier(hote string, quand time.Time, typ, doublon string) string {
	suffixe := ""
	if typ != agentproto.TypeDepotRunning {
		suffixe = "-" + typ
	}
	return hote + "_" + quand.Format("2006-01-02_1504") + suffixe + doublon + ".cfg"
}

// deposer garde la configuration en fichier du site (voir Deposer) ;
// tftp : arrivée par TFTP (HandlerTFTP), execID étant alors l'exécution
// qui l'attendait, ou "" (agent plus ancien).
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
			// Une exécution du hub est connue dès son lancement : refusée
			// comme dans executions.HandlerDepots.
			return 0, ErrExecution
		case errors.Is(err, sql.ErrNoRows): // exécution locale pas encore connue : site du boîtier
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

	// Rangement : le dossier Configurations du site ; sans site, une
	// exécution garde son dépôt (rien de rangé), un dépôt TFTP va au
	// dossier des configurations sans site.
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
			// Dépôt TFTP d'un agent sans fenêtres : rien ne l'attendait.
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

// nomDeConnexion rend le nom affiché de la connexion de l'exécution s'il
// est un nom d'hôte propre, sinon nomParDefaut.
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
