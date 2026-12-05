package console

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
)

// enregistrement écrit une session de terminal en asciicast v2, chiffré,
// dans <Donnees>/sessions/<id>.cast.rlv, et tient sa ligne sessions_terminal.
// Ligne et fichier naissent au premier octet échangé (demarrer) : une
// ouverture sans rien d'échangé (page rechargée) ne laisse aucune trace ;
// les évènements d'avant (marqueurs, tailles) sont alors écrits à leur
// instant. Il n'est pas sûr en concurrence : la salle le protège par son
// verrou.
type enregistrement struct {
	d            *app.Deps
	cible        Cible
	u            *app.Utilisateur
	cols, lignes int
	id           int64
	debut        time.Time
	demarre      bool
	attente      [][]byte // évènements d'avant demarrer
	f            *os.File
	w            io.WriteCloser
	octets       int64
	reste        []byte // fin de sortie coupée au milieu d'un caractère UTF-8
	err          error
	errCreation  error
	signale      bool // erreur de création déjà traitée par la salle
}

// nouvelEnregistrement prépare l'enregistrement d'une session ouverte
// maintenant ; rien n'est écrit avant demarrer.
func nouvelEnregistrement(d *app.Deps, c Cible, u *app.Utilisateur, cols, lignes int) (*enregistrement, error) {
	return &enregistrement{d: d, cible: c, u: u, cols: cols, lignes: lignes, debut: time.Now()}, nil
}

// demarrer crée la ligne sessions_terminal et le fichier chiffré, écrit
// l'en-tête asciicast et les évènements en attente ; sans effet ensuite.
// Rend l'erreur de création (errCreation), gardée.
func (e *enregistrement) demarrer() error {
	if e.demarre {
		return e.errCreation
	}
	e.demarre = true
	if e.errCreation = e.creer(); e.errCreation != nil && e.err == nil {
		e.err = e.errCreation
	}
	return e.errCreation
}

func (e *enregistrement) creer() error {
	d, c, debut := e.d, e.cible, e.debut
	titre := c.Boitier + " · " + c.nom()
	typ, port := "console", sql.NullString{String: c.Port, Valid: true}
	switch {
	case c.shell():
		typ, port = "shell", sql.NullString{}
	case c.ssh != nil:
		typ = "ssh" // port_id : « ssh:<adresse> », valeur de la connexion
	}
	ctx := context.Background()
	res, err := d.DB.ExecContext(ctx,
		`INSERT INTO sessions_terminal (boitier_id, port_id, type, ouverte_par, debut, octets, titre) VALUES (?, ?, ?, ?, ?, 0, ?)`,
		c.BoitierID, port, typ, e.u.ID, debut.Unix(), titre)
	if err != nil {
		return err
	}
	if e.id, err = res.LastInsertId(); err != nil {
		return err
	}
	chemin := filepath.Join("sessions", strconv.FormatInt(e.id, 10)+".cast.rlv")
	complet := filepath.Join(d.Cfg.Donnees, chemin)
	if err := os.MkdirAll(filepath.Dir(complet), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(complet, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	e.f = f
	if e.w, err = d.Cles.Ecrivain(f); err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE sessions_terminal SET chemin = ? WHERE id = ?`, filepath.ToSlash(chemin), e.id); err != nil {
		return err
	}
	entete, _ := json.Marshal(struct {
		Version   int    `json:"version"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Timestamp int64  `json:"timestamp"`
		Title     string `json:"title"`
	}{2, e.cols, e.lignes, debut.Unix(), titre})
	e.ligne(entete)
	for _, l := range e.attente {
		e.ligne(l)
	}
	e.attente = nil
	return e.err
}

func (e *enregistrement) ligne(b []byte) {
	if e.err != nil || e.w == nil {
		return
	}
	if _, err := e.w.Write(append(b, '\n')); err != nil {
		e.err = err
	}
}

func (e *enregistrement) evenement(code, donnees string) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode([]any{json.Number(strconv.FormatFloat(time.Since(e.debut).Seconds(), 'f', 6, 64)), code, donnees})
	l := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	if !e.demarre {
		e.attente = append(e.attente, l)
		return
	}
	e.ligne(l)
}

// sortie enregistre un morceau de sortie. Un caractère UTF-8 coupé entre
// deux morceaux est gardé pour le suivant, afin de ne pas l'altérer.
func (e *enregistrement) sortie(p []byte) {
	if len(p) == 0 {
		return
	}
	e.demarrer()
	e.octets += int64(len(p))
	b := append(e.reste, p...)
	n := len(b)
	for i := 1; i <= utf8.UTFMax-1 && i <= len(b); i++ {
		c := b[len(b)-i]
		if c < utf8.RuneSelf {
			break
		}
		if utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				n = len(b) - i
			}
			break
		}
	}
	e.reste = append([]byte(nil), b[n:]...)
	if n > 0 {
		e.evenement("o", string(b[:n]))
	}
}

// marque ajoute un marqueur (évènement "m").
func (e *enregistrement) marque(texte string) { e.evenement("m", texte) }

// redimension enregistre un changement de taille (évènement "r").
func (e *enregistrement) redimension(cols, lignes int) {
	e.evenement("r", fmt.Sprintf("%dx%d", cols, lignes))
}

// clore termine le fichier et renseigne fin et octets ; sans effet pour
// une session restée vide (jamais démarrée).
func (e *enregistrement) clore(ctx context.Context) error {
	if !e.demarre {
		return nil
	}
	if len(e.reste) > 0 {
		e.evenement("o", string(e.reste))
		e.reste = nil
	}
	err := e.err
	if e.w != nil {
		if errw := e.w.Close(); err == nil {
			err = errw
		}
	}
	if e.f != nil {
		if errf := e.f.Close(); err == nil {
			err = errf
		}
	}
	if e.id == 0 {
		return err
	}
	if _, errdb := e.d.DB.ExecContext(ctx, `UPDATE sessions_terminal SET fin = ?, octets = ? WHERE id = ?`,
		time.Now().Unix(), e.octets, e.id); err == nil {
		err = errdb
	}
	return err
}
