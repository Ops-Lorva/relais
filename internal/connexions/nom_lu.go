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

// Executeur écrit en base : *sql.DB, ou *sql.Tx d'une écriture plus large
// (état d'un boîtier).
type Executeur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// NoterNomLuDans note par ex le nom d'hôte lu sur l'invite de la
// connexion : nom_lu seulement, jamais nom_choisi. Un nom qui n'est pas
// un nom d'hôte propre est refusé (ErrNom), une valeur illisible aussi
// (ErrInconnue). Une connexion inconnue, retirée ou non déclarée n'est
// pas créée : rien n'est écrit.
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
	// TailleFinLue : fin du flux gardée pour y lire l'invite (sa dernière
	// ligne, une invite coupée entre deux lectures comprise).
	TailleFinLue = 512
	// IntervalleNomLu : au plus une écriture du nom lu par connexion et
	// par intervalle.
	IntervalleNomLu = time.Minute
	// delaiNomLu borne une écriture du nom lu.
	delaiNomLu = 5 * time.Second
)

// Lecteur lit le nom d'hôte sur l'invite du flux d'une connexion ouverte
// depuis le hub (console, session SSH) et le note (NoterNomLu) au plus
// une fois par IntervalleNomLu, seulement s'il change. L'écriture se fait
// hors du flux, dans une goroutine, une à la fois : Lire n'attend jamais
// la base.
type Lecteur struct {
	boitierID int64
	valeur    string

	// Remplacés dans les tests.
	maintenant func() time.Time
	noter      func(ctx context.Context, boitierID int64, valeur, nom string) error

	mu      sync.Mutex
	fin     []byte    // TailleFinLue derniers octets reçus
	dernier string    // dernier nom noté
	noteLe  time.Time // instant de la dernière écriture lancée
	enCours sync.WaitGroup
	occupe  bool // une écriture en cours
}

// NouveauLecteur rend un lecteur d'invite pour la connexion valeur
// (« console:console1 », « ssh:192.0.2.10 ») du boîtier.
func NouveauLecteur(d *app.Deps, boitierID int64, valeur string) *Lecteur {
	l := &Lecteur{boitierID: boitierID, valeur: valeur, maintenant: time.Now}
	l.noter = func(ctx context.Context, boitierID int64, valeur, nom string) error {
		return NoterNomLu(ctx, d, boitierID, valeur, nom)
	}
	return l
}

// Lire passe au lecteur la sortie p du flux.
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

// Attendre attend la fin de l'écriture en cours, s'il y en a une.
func (l *Lecteur) Attendre() { l.enCours.Wait() }
