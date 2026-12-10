package connexions

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/invite"
)

// Executeur writes to the database: *sql.DB, or the *sql.Tx of a wider
// write (a box's state).
type Executeur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// NoterNomLuDans records through ex the host name read from the
// connection's prompt: nom_lu only, never nom_choisi. A name that is not
// a clean host name is refused (ErrNom), an unreadable value too
// (ErrInconnue). An unknown, removed or undeclared connection is not
// created: nothing is written.
func NoterNomLuDans(ctx context.Context, ex Executeur, boitierID int64, valeur, nom string) error {
	nom, ok := invite.Propre(nom)
	if !ok {
		return ErrNom
	}
	c, ok := lireValeur(valeur)
	if !ok {
		return ErrInconnue
	}
	maintenant := time.Now().Unix()
	var err error
	if c.console {
		_, err = ex.ExecContext(ctx, `UPDATE ports_console SET nom_lu = ?, nom_lu_le = ? WHERE boitier_id = ? AND port_id = ?`,
			nom, maintenant, boitierID, c.port)
	} else {
		_, err = ex.ExecContext(ctx, `UPDATE connexions_declarees SET nom_lu = ?, nom_lu_le = ?
			WHERE boitier_id = ? AND type = ? AND adresse = ? AND retiree_le IS NULL`, nom, maintenant, boitierID, c.typ, c.adresse)
	}
	return err
}

const (
	// TailleFinLue: end of the stream kept to read the prompt from it (its
	// last line, including a prompt cut between two reads).
	TailleFinLue = 512
	// IntervalleNomLu: at most one write of the read name per connection and
	// per interval.
	IntervalleNomLu = time.Minute
	// delaiNomLu bounds a write of the read name.
	delaiNomLu = 5 * time.Second
)

// Lecteur reads the host name from the prompt of the stream of a
// connection opened from the hub (console, SSH session) and records it
// (NoterNomLu) at most once per IntervalleNomLu, only if it changes. The
// write is done outside the stream, in a goroutine, one at a time: Lire
// never waits for the database.
type Lecteur struct {
	boitierID int64
	valeur    string

	// Replaced in tests.
	maintenant func() time.Time
	noter      func(ctx context.Context, boitierID int64, valeur, nom string) error

	mu      sync.Mutex
	fin     []byte    // last TailleFinLue bytes received
	dernier string    // last name recorded
	noteLe  time.Time // time of the last write started
	enCours sync.WaitGroup
	occupe  bool // a write in progress
}

// NouveauLecteur returns a prompt reader for connection valeur
// ("console:console1", "ssh:192.0.2.10") of the box.
func NouveauLecteur(d *app.Deps, boitierID int64, valeur string) *Lecteur {
	l := &Lecteur{boitierID: boitierID, valeur: valeur, maintenant: time.Now}
	l.noter = func(ctx context.Context, boitierID int64, valeur, nom string) error {
		return NoterNomLu(ctx, d, boitierID, valeur, nom)
	}
	return l
}

// Lire passes the stream's output p to the reader.
func (l *Lecteur) Lire(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(p) >= TailleFinLue {
		l.fin = append(l.fin[:0], p[len(p)-TailleFinLue:]...)
	} else {
		if dep := len(l.fin) + len(p) - TailleFinLue; dep > 0 {
			l.fin = l.fin[:copy(l.fin, l.fin[dep:])]
		}
		l.fin = append(l.fin, p...)
	}
	nom, ok := invite.Lire(l.fin)
	if !ok || nom == l.dernier || l.occupe {
		return
	}
	maintenant := l.maintenant()
	if !l.noteLe.IsZero() && maintenant.Sub(l.noteLe) < IntervalleNomLu {
		return
	}
	l.dernier, l.noteLe, l.occupe = nom, maintenant, true
	l.enCours.Add(1)
	go func() {
		defer l.enCours.Done()
		ctx, fin := context.WithTimeout(context.Background(), delaiNomLu)
		defer fin()
		if err := l.noter(ctx, l.boitierID, l.valeur, nom); err != nil {
			log.Printf("connexions: nom lu de %s (boîtier %d) : %v", l.valeur, l.boitierID, err)
		}
		l.mu.Lock()
		l.occupe = false
		l.mu.Unlock()
	}()
}

// Attendre waits for the end of the write in progress, if there is one.
func (l *Lecteur) Attendre() { l.enCours.Wait() }
