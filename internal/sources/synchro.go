package sources

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// ErrEnCours signale une synchronisation déjà en cours pour la source.
var ErrEnCours = errors.New("synchronisation déjà en cours")

// Rythme de la synchronisation périodique. Variables pour les tests.
var (
	premierDelai = time.Minute // après le démarrage du hub
	pas          = time.Minute // entre deux examens des sources
)

// enCours tient les sources en cours de synchronisation : une à la fois
// par source.
var enCours sync.Map

func prendre(id int64) bool {
	_, pris := enCours.LoadOrStore(id, true)
	return !pris
}

func rendre(id int64) { enCours.Delete(id) }

// Synchroniser lit la révision courante de la source et, si elle a changé
// (ou si la dernière synchronisation a laissé une erreur), télécharge,
// valide et stocke son contenu. Un échec est noté dans l'erreur de la
// source et au journal ; aucun élément n'est alors retiré. Rend ErrEnCours
// si la source est déjà en cours de synchronisation.
func Synchroniser(ctx context.Context, d *app.Deps, id int64) error {
	if !prendre(id) {
		return ErrEnCours
	}
	defer rendre(id)
	s, secret, err := lireSource(ctx, d, id)
	if err != nil {
		return err
	}
	if err := synchroniser(ctx, d, s, secret); err != nil {
		echec(ctx, d, s, err)
		return err
	}
	return nil
}

func synchroniser(ctx context.Context, d *app.Deps, s Source, secret string) error {
	// Une erreur en cours force un nouveau téléchargement : elle disparaît
	// si la cause est réglée, elle est recalculée sinon.
	connue := s.Revision
	if s.Erreur != "" {
		connue = ""
	}
	var corps io.ReadCloser
	revision := ""
	switch s.Type {
	case "github":
		rev, err := revisionGitHub(ctx, s, secret)
		if errors.Is(err, errDepotVide) {
			return depotVide(ctx, d, s, connue)
		}
		if err != nil {
			return err
		}
		if rev == connue {
			return inchangee(ctx, d, s.ID)
		}
		if corps, err = archiveGitHub(ctx, s, secret, rev); err != nil {
			return err
		}
		revision = rev
	case "archive":
		demande := s
		demande.Revision = connue
		c, etag, inchange, err := archiveHTTP(ctx, demande, secret)
		if err != nil {
			return err
		}
		if inchange {
			return inchangee(ctx, d, s.ID)
		}
		corps, revision = c, etag
	default:
		return fmt.Errorf("type de source inconnu : %q", s.Type)
	}
	defer corps.Close()

	travail, err := dossierExtraction(d, s.ID)
	if err != nil {
		return err
	}
	defer func() {
		if err := ranger(d, s.ID, travail, revision); err != nil {
			log.Printf("sources: %s : rangement de l'extraction : %v", s.Nom, err)
		}
	}()
	h := sha256.New()
	if err := extraire(io.TeeReader(corps, h), travail); err != nil {
		return err
	}
	if revision == "" {
		revision = hex.EncodeToString(h.Sum(nil))
		if revision == connue {
			return inchangee(ctx, d, s.ID)
		}
	}
	lus, refus, err := lire(travail)
	if err != nil {
		return err
	}
	b, err := enregistrer(ctx, d, s, revision, lus, refus)
	if err != nil {
		return err
	}
	return ecrireJournal(ctx, d, nil, "journal.source_synced",
		fmt.Sprintf("%s · %s · +%d ~%d −%d", s.Nom, nomSur(revision), b.ajoutes, b.changes, b.disparus))
}

// inchangee note une synchronisation sans nouvelle révision.
func inchangee(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE sources SET synchro_le = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// depotVide applique un dépôt GitHub sans commit : ce n'est pas un échec,
// la source n'a plus d'élément et sa révision devient revisionVide.
func depotVide(ctx context.Context, d *app.Deps, s Source, connue string) error {
	if connue == revisionVide {
		return inchangee(ctx, d, s.ID)
	}
	b, err := enregistrer(ctx, d, s, revisionVide, nil, nil)
	if err != nil {
		return err
	}
	return ecrireJournal(ctx, d, nil, "journal.source_synced",
		fmt.Sprintf("%s · %s · +%d ~%d −%d", s.Nom, revisionVide, b.ajoutes, b.changes, b.disparus))
}

// echec note l'erreur dans la source, et au journal si elle est nouvelle :
// une erreur identique à la précédente n'y revient pas à chaque essai. La
// révision et les éléments restent.
func echec(ctx context.Context, d *app.Deps, s Source, cause error) {
	log.Printf("sources: %s : synchronisation : %v", s.Nom, cause)
	ctx = context.WithoutCancel(ctx)
	if _, err := d.DB.ExecContext(ctx, `UPDATE sources SET erreur = ?, synchro_le = ? WHERE id = ?`,
		cause.Error(), time.Now().Unix(), s.ID); err != nil {
		log.Printf("sources: %s : %v", s.Nom, err)
	}
	if s.Erreur == cause.Error() {
		return
	}
	if err := ecrireJournal(ctx, d, nil, "journal.source_sync_failed", s.Nom+" · "+cause.Error()); err != nil {
		log.Printf("sources: journal : %v", err)
	}
}

// Demarrer lance la synchronisation périodique des sources actives, une
// première fois une minute après le démarrage, puis selon l'intervalle de
// chacune (15 min au moins), jusqu'à la fin de ctx.
func Demarrer(ctx context.Context, d *app.Deps) { demarrer(ctx, d) }

// demarrer fait Demarrer et rend un canal fermé quand la boucle s'arrête.
func demarrer(ctx context.Context, d *app.Deps) <-chan struct{} {
	fini := make(chan struct{})
	attente, suivant := premierDelai, pas
	go func() {
		defer close(fini)
		t := time.NewTimer(attente)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			echues(ctx, d)
			t.Reset(suivant)
		}
	}()
	return fini
}

// echues synchronise, l'une après l'autre, les sources actives dont
// l'intervalle est écoulé.
func echues(ctx context.Context, d *app.Deps) {
	l, err := Lister(ctx, d)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("sources: %v", err)
		}
		return
	}
	maintenant := time.Now()
	for _, s := range l {
		if !s.Active || ctx.Err() != nil {
			continue
		}
		if s.SynchroLe != 0 && maintenant.Before(time.Unix(s.SynchroLe, 0).Add(max(s.Intervalle, IntervalleMin))) {
			continue
		}
		// L'échec est déjà noté dans la source et au journal.
		Synchroniser(ctx, d, s.ID)
	}
}
