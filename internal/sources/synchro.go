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

// ErrEnCours signals a synchronisation already in progress for the
// source.
var ErrEnCours = errors.New("synchronisation déjà en cours")

// Rhythm of the periodic synchronisation. Variables for the tests.
var (
	premierDelai = time.Minute // after the hub starts
	pas          = time.Minute // between two scans of the sources
)

// enCours holds the sources being synchronised: one at a time per
// source.
var enCours sync.Map

func prendre(id int64) bool {
	_, pris := enCours.LoadOrStore(id, true)
	return !pris
}

func rendre(id int64) { enCours.Delete(id) }

// Synchroniser reads the source's current revision and, if it has changed
// (or if the last synchronisation left an error), downloads, validates
// and stores its content. A failure is recorded in the source's error and
// in the log; no element is then removed. Returns ErrEnCours if the
// source is already being synchronised.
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
	// A pending error forces a new download: it disappears if the cause is
	// fixed, it is recomputed otherwise.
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

// inchangee records a synchronisation without a new revision.
func inchangee(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE sources SET synchro_le = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// depotVide applies a GitHub repository without a commit: it is not a
// failure, the source has no more elements and its revision becomes
// revisionVide.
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

// echec records the error in the source, and in the log if it is new: an
// error identical to the previous one does not come back there at each
// attempt. The revision and the elements stay.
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

// Demarrer runs the periodic synchronisation of the active sources, a
// first time one minute after startup, then according to the interval of
// each (15 min at least), until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) { demarrer(ctx, d) }

// demarrer does Demarrer and returns a channel closed when the loop stops.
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

// echues synchronises, one after the other, the active sources whose
// interval has elapsed.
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
		// The failure is already recorded in the source and in the log.
		Synchroniser(ctx, d, s.ID)
	}
}
