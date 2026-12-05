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
// Il n'est pas sûr en concurrence : la salle le protège par son verrou.
type enregistrement struct {
	d      *app.Deps
	id     int64
	debut  time.Time
	f      *os.File
	w      io.WriteCloser
	octets int64
	reste  []byte // fin de sortie coupée au milieu d'un caractère UTF-8
	err    error
}

// nouvelEnregistrement crée la ligne sessions_terminal et le fichier chiffré,
// puis écrit l'en-tête asciicast.
func nouvelEnregistrement(d *app.Deps, c Cible, u *app.Utilisateur, cols, lignes int) (*enregistrement, error) {
	debut := time.Now()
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
		c.BoitierID, port, typ, u.ID, debut.Unix(), titre)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	chemin := filepath.Join("sessions", strconv.FormatInt(id, 10)+".cast.rlv")
	complet := filepath.Join(d.Cfg.Donnees, chemin)
	e := &enregistrement{d: d, id: id, debut: debut}
	if err := os.MkdirAll(filepath.Dir(complet), 0o700); err != nil {
		e.clore(ctx)
		return nil, err
	}
	f, err := os.OpenFile(complet, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		e.clore(ctx)
		return nil, err
	}
	e.f = f
	if e.w, err = d.Cles.Ecrivain(f); err != nil {
		f.Close()
		e.f = nil
		e.clore(ctx)
		return nil, err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE sessions_terminal SET chemin = ? WHERE id = ?`, filepath.ToSlash(chemin), id); err != nil {
		e.clore(ctx)
		return nil, err
	}
	entete, _ := json.Marshal(struct {
		Version   int    `json:"version"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Timestamp int64  `json:"timestamp"`
		Title     string `json:"title"`
	}{2, cols, lignes, debut.Unix(), titre})
	e.ligne(entete)
	return e, nil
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
	e.ligne(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// sortie enregistre un morceau de sortie. Un caractère UTF-8 coupé entre
// deux morceaux est gardé pour le suivant, afin de ne pas l'altérer.
func (e *enregistrement) sortie(p []byte) {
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

// clore termine le fichier et renseigne fin et octets.
func (e *enregistrement) clore(ctx context.Context) error {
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
	if _, errdb := e.d.DB.ExecContext(ctx, `UPDATE sessions_terminal SET fin = ?, octets = ? WHERE id = ?`,
		time.Now().Unix(), e.octets, e.id); err == nil {
		err = errdb
	}
	return err
}
