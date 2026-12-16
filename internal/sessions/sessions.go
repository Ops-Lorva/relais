package sessions

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// lignesListe is the number of sessions per page of the list.
const lignesListe = 200

// session is a row of sessions_terminal, with its labels.
type session struct {
	ID          int64
	BoitierID   int64
	Boitier     string
	Port        string // connection name (connexions.NomDe)
	Type        string // console | shell
	Personne    string
	Debut       int64
	Fin         sql.NullInt64
	Octets      int64
	Chemin      sql.NullString
	Interrompue bool
	SiteID      *int64
}

// Shell says whether the session is that of the box's shell (without a
// port).
func (s session) Shell() bool { return s.Type == "shell" }

// EnCours says whether the session is still open: no replay.
func (s session) EnCours() bool { return !s.Fin.Valid }

// Duree returns "42 s", "23 min", "1 h 05", or "—" in progress.
func (s session) Duree() string {
	if !s.Fin.Valid {
		return "—"
	}
	d := max(s.Fin.Int64-s.Debut, 0)
	switch {
	case d < 60:
		return fmt.Sprintf("%d s", d)
	case d < 3600:
		return fmt.Sprintf("%d min", d/60)
	}
	return fmt.Sprintf("%d h %02d", d/3600, d%3600/60)
}

// Plage returns "17:40 → 18:03", in the container's time zone.
func (s session) Plage() string {
	p := time.Unix(s.Debut, 0).In(time.Local).Format("15:04") + " → "
	if !s.Fin.Valid {
		return p + "…"
	}
	return p + time.Unix(s.Fin.Int64, 0).In(time.Local).Format("15:04")
}

// Jour returns "01/12".
func (s session) Jour() string { return time.Unix(s.Debut, 0).In(time.Local).Format("02/01") }

// selectSession reads a session and the chosen and read names of its
// connection: the box's console, or last declared address (even removed
// since).
const selectSession = `SELECT s.id, s.boitier_id, b.nom, IFNULL(s.port_id, ''), IFNULL(p.nom_choisi, IFNULL(c.nom_choisi, '')),
	IFNULL(p.nom_lu, IFNULL(c.nom_lu, '')), IFNULL(s.type, 'console'), IFNULL(u.nom, ''),
	s.debut, s.fin, IFNULL(s.octets, 0), s.chemin, s.interrompue, b.site_id
	FROM sessions_terminal s JOIN boitiers b ON b.id = s.boitier_id
	LEFT JOIN ports_console p ON p.boitier_id = s.boitier_id AND p.port_id = s.port_id
	LEFT JOIN connexions_declarees c ON c.id = (SELECT MAX(id) FROM connexions_declarees
		WHERE boitier_id = s.boitier_id AND type || ':' || adresse = s.port_id)
	LEFT JOIN utilisateurs u ON u.id = s.ouverte_par`

func scanner(ctx context.Context, sc interface{ Scan(...any) error }) (session, error) {
	var s session
	var port, choisi, lu string
	var site sql.NullInt64
	err := sc.Scan(&s.ID, &s.BoitierID, &s.Boitier, &port, &choisi, &lu, &s.Type, &s.Personne, &s.Debut, &s.Fin, &s.Octets, &s.Chemin, &s.Interrompue, &site)
	if site.Valid {
		s.SiteID = &site.Int64
	}
	if port != "" {
		s.Port = connexions.NomDe(ctx, port, choisi, lu)
	}
	return s, err
}

// chercher returns session id if u sees its box and can replay it
// (sessions.toutes, or sessions.siennes for a session they opened); ok
// false otherwise, without distinguishing the absent from the invisible.
func chercher(r *http.Request, d *app.Deps) (session, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return session{}, false, nil
	}
	s, err := scanner(r.Context(), d.DB.QueryRowContext(r.Context(), selectSession+` WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return session{}, false, nil
	}
	if err != nil {
		return session{}, false, err
	}
	u := app.UtilisateurDe(r.Context())
	if !auth.PeutVoirSite(u, s.SiteID) {
		return session{}, false, nil
	}
	if !u.Peut(droits.SessionsToutes) {
		// Without sessions.toutes: only one's own, with sessions.siennes.
		var sienne bool
		err := d.DB.QueryRowContext(r.Context(), `SELECT IFNULL(ouverte_par = ?, 0) FROM sessions_terminal WHERE id = ?`, u.ID, id).Scan(&sienne)
		if err != nil {
			return session{}, false, err
		}
		if !sienne || !u.Peut(droits.SessionsSiennes) {
			return session{}, false, nil
		}
	}
	return s, true, nil
}

type choix struct {
	ID     int64
	Nom    string
	Choisi bool
}

type vueListe struct {
	Sessions  []session
	Boitiers  []choix
	Personnes []choix
	Boitier   int64 // current filter, 0 = all
	Personne  int64 // current "ouverte par" filter, 0 = all
	Suite     int64 // ?before= of the next page, 0 if there is none
}

// pageListe lists the sessions of the visible boxes, from the most recent
// to the oldest; ?device=<id> and ?user=<id> filter, ?before=<id> gives
// the next page.
func pageListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	entier := func(cle string) int64 {
		n, _ := strconv.ParseInt(r.URL.Query().Get(cle), 10, 64)
		return max(n, 0)
	}
	v := vueListe{Boitier: entier("device"), Personne: entier("user")}
	avant := entier("before")
	u := app.UtilisateurDe(ctx)
	filtre, fargs := auth.FiltreBoitiers(u, "b")
	switch {
	case u.Peut(droits.SessionsToutes):
	case u.Peut(droits.SessionsSiennes):
		v.Personne = u.ID
	default:
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}

	err := func() error {
		requete := selectSession + ` WHERE ` + filtre
		args := append([]any(nil), fargs...)
		if v.Boitier != 0 {
			requete += ` AND s.boitier_id = ?`
			args = append(args, v.Boitier)
		}
		if v.Personne != 0 {
			requete += ` AND s.ouverte_par = ?`
			args = append(args, v.Personne)
		}
		if avant != 0 {
			requete += ` AND s.id < ?`
			args = append(args, avant)
		}
		requete += ` ORDER BY s.id DESC LIMIT ?`
		args = append(args, lignesListe+1)
		rows, err := d.DB.QueryContext(ctx, requete, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanner(ctx, rows)
			if err != nil {
				return err
			}
			v.Sessions = append(v.Sessions, s)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		rows, err = d.DB.QueryContext(ctx, `SELECT DISTINCT b.id, b.nom FROM boitiers b JOIN sessions_terminal s ON s.boitier_id = b.id
			WHERE `+filtre+` ORDER BY b.nom COLLATE NOCASE`, fargs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c choix
			if err := rows.Scan(&c.ID, &c.Nom); err != nil {
				return err
			}
			c.Choisi = c.ID == v.Boitier
			v.Boitiers = append(v.Boitiers, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		// Disabled accounts after the active ones.
		rows, err = d.DB.QueryContext(ctx, `SELECT DISTINCT u.id, u.nom FROM utilisateurs u JOIN sessions_terminal s ON s.ouverte_par = u.id
			JOIN boitiers b ON b.id = s.boitier_id WHERE `+filtre+` ORDER BY u.actif DESC, u.nom COLLATE NOCASE`, fargs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c choix
			if err := rows.Scan(&c.ID, &c.Nom); err != nil {
				return err
			}
			c.Choisi = c.ID == v.Personne
			v.Personnes = append(v.Personnes, c)
		}
		return rows.Err()
	}()
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if len(v.Sessions) > lignesListe {
		v.Sessions = v.Sessions[:lignesListe]
		v.Suite = v.Sessions[lignesListe-1].ID
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "sessions.list.title"), Nav: "sessions", Donnees: v})
}

// pageRelecture displays a session; the player loads /cast, except for a
// session in progress.
func pageRelecture(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok, err := chercher(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sessions.error.not_found"))
		return
	}
	ui.Afficher(w, r, gabarits, "relecture", ui.Page{Titre: s.Boitier + " · " + i18n.TC(r.Context(), "sessions.replay.title", s.Jour()), Nav: "sessions", Donnees: s})
}

// cast serves the decrypted asciicast; ?download=1 makes it an
// attachment, logged. Session in progress: 409.
func cast(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	s, ok, err := chercher(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok || (s.Chemin.String == "" && !s.Interrompue) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sessions.error.not_found"))
		return
	}
	if s.EnCours() {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "sessions.error.live"))
		return
	}
	chemin := filepath.Join(d.Cfg.Donnees, filepath.FromSlash(s.Chemin.String))

	var src io.Reader
	var fermer func()
	switch {
	case s.Chemin.String == "":
		src, fermer = bytes.NewReader(nil), func() {}
	case s.Interrompue:
		src, fermer, err = lecteurInterrompu(d, chemin)
	default:
		src, fermer, err = lecteur(d, chemin)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer fermer()

	w.Header().Set("Content-Type", "application/x-asciicast")
	if r.URL.Query().Get("download") == "1" {
		u := app.UtilisateurDe(ctx)
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &s.BoitierID, "sessions.audit.downloaded", strconv.FormatInt(s.ID, 10)); err != nil {
			erreurInterne(w, r, err)
			return
		}
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="session-%d.cast"`, s.ID))
	}
	if _, err := io.Copy(w, src); err != nil {
		// Headers gone: the response stops there.
		log.Printf("sessions: lecture de la session %d : %v", s.ID, err)
	}
}

// lecteur opens a normally closed recording.
func lecteur(d *app.Deps, chemin string) (io.Reader, func(), error) {
	f, err := os.Open(chemin)
	if err != nil {
		return nil, nil, err
	}
	l, err := d.Cles.Lecteur(f)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return l, func() { f.Close() }, nil
}

// lecteurInterrompu returns what is readable of a recording left open by
// a hub stopped abruptly: the complete lines contained in the
// authenticated blocks, nothing at all if no block is readable.
func lecteurInterrompu(d *app.Deps, chemin string) (io.Reader, func(), error) {
	rien := func() {}
	// The hub may have stopped after closing the writer: the file is then
	// whole and reads as is.
	if l, fermer, err := lecteur(d, chemin); err == nil {
		_, err = io.Copy(io.Discard, l)
		fermer()
		if err == nil {
			return lecteur(d, chemin)
		}
	}
	f, err := os.Open(chemin)
	if errors.Is(err, os.ErrNotExist) {
		return bytes.NewReader(nil), rien, nil
	}
	if err != nil {
		return nil, nil, err
	}
	// The reader takes as last the block that precedes the end of the file;
	// without a closed writer, no block is marked last. A byte added after
	// the end makes each complete block read as an intermediate block: all
	// authenticate, the read then fails on the added byte.
	l, err := d.Cles.Lecteur(io.MultiReader(f, bytes.NewReader([]byte{0})))
	if err != nil {
		f.Close()
		return bytes.NewReader(nil), rien, nil
	}
	return &lignesCompletes{r: l}, func() { f.Close() }, nil
}

// lignesCompletes returns the whole lines of r and stops without error at
// the first read error, discarding the unfinished line.
type lignesCompletes struct {
	r      io.Reader
	tampon []byte // read, not yet returned
	pret   int    // tampon[:pret] ends with a newline
	fini   bool
}

func (l *lignesCompletes) Read(p []byte) (int, error) {
	for l.pret == 0 {
		if l.fini {
			return 0, io.EOF
		}
		var b [32 << 10]byte
		n, err := l.r.Read(b[:])
		l.tampon = append(l.tampon, b[:n]...)
		if i := bytes.LastIndexByte(l.tampon, '\n'); i >= 0 {
			l.pret = i + 1
		}
		if err != nil {
			l.fini = true
		}
	}
	n := copy(p, l.tampon[:l.pret])
	l.tampon = l.tampon[n:]
	l.pret -= n
	return n, nil
}

// MarquerInterrompues closes the sessions left open (fin NULL) by a hub
// stopped abruptly, to be called at startup before accepting connections.
// fin receives the time of the recording's last write (at the earliest
// the start), interrompue goes to 1; nothing is deleted. Returns the
// number of marked sessions.
func MarquerInterrompues(ctx context.Context, d *app.Deps) (int, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, debut, IFNULL(chemin, '') FROM sessions_terminal WHERE fin IS NULL`)
	if err != nil {
		return 0, err
	}
	type ouverte struct {
		id, debut int64
		chemin    string
	}
	var ouvertes []ouverte
	for rows.Next() {
		var o ouverte
		if err := rows.Scan(&o.id, &o.debut, &o.chemin); err != nil {
			rows.Close()
			return 0, err
		}
		ouvertes = append(ouvertes, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	maintenant := time.Now().Unix()
	for _, o := range ouvertes {
		fin := o.debut
		if o.chemin != "" {
			if fi, err := os.Stat(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(o.chemin))); err == nil {
				fin = min(max(fin, fi.ModTime().Unix()), max(maintenant, o.debut))
			}
		}
		if _, err := d.DB.ExecContext(ctx, `UPDATE sessions_terminal SET fin = ?, interrompue = 1 WHERE id = ? AND fin IS NULL`, fin, o.id); err != nil {
			return 0, err
		}
	}
	return len(ouvertes), nil
}
