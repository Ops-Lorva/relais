package bastion

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

const (
	// essaisMax is the number of authentication failures allowed to an
	// address (a /64 in IPv6) per window; beyond it, its connections are
	// closed before the handshake.
	essaisMax     = 20
	essaisFenetre = time.Minute
)

// Extensions of an authenticated connection's permissions.
const (
	extUtilisateur = "relais-utilisateur"
	extEmpreinte   = "relais-empreinte"
)

var errRefus = errors.New("bastion: clé refusée")

// limiteur counts the authentication failures per address over a sliding
// window.
type limiteur struct {
	mu     sync.Mutex
	echecs map[string][]time.Time
}

// bloque says whether cle has used up its attempts.
func (l *limiteur) bloque(cle string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recents(cle, maintenant)) >= essaisMax
}

// noter counts a failure for cle.
func (l *limiteur) noter(cle string, maintenant time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.echecs == nil {
		l.echecs = map[string][]time.Time{}
	}
	if len(l.echecs) > 10000 {
		for k := range l.echecs {
			if len(l.recents(k, maintenant)) == 0 {
				delete(l.echecs, k)
			}
		}
	}
	l.echecs[cle] = append(l.recents(cle, maintenant), maintenant)
}

// recents returns, under l.mu, cle's failures still within the window.
func (l *limiteur) recents(cle string, maintenant time.Time) []time.Time {
	limite := maintenant.Add(-essaisFenetre)
	e, ok := l.echecs[cle]
	if !ok {
		return nil
	}
	i := 0
	for i < len(e) && !e[i].After(limite) {
		i++
	}
	l.echecs[cle] = e[i:]
	return e[i:]
}

// cleAdresse returns the counting key of a connection's remote address.
func cleAdresse(a net.Addr) string {
	return app.CleLimite(hote(a))
}

// hote returns the IP of a connection address, without the port.
func hote(a net.Addr) string {
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}

// authentifier accepts the key if it is a current key of an active
// account designated by its short identifier or its e-mail. Nothing is
// cached: a removal applies to the next connection.
func (s *Serveur) authentifier(c ssh.ConnMetadata, cle ssh.PublicKey) (*ssh.Permissions, error) {
	id, err := s.verifierCle(context.Background(), c.User(), cle)
	if err != nil {
		s.limite.noter(cleAdresse(c.RemoteAddr()), time.Now())
		// No account linked: the name typed may be anyone's.
		if _, jerr := journal.EcrireEchec(context.Background(), s.d.DB, nil, "", nil, "journal.ssh_jump_refused",
			hote(c.RemoteAddr())+" · "+nomBorne(c.User()), cleAdresse(c.RemoteAddr())); jerr != nil {
			log.Printf("bastion: journal: %v", jerr)
		}
		return nil, errRefus
	}
	return &ssh.Permissions{Extensions: map[string]string{
		extUtilisateur: strconv.FormatInt(id, 10),
		extEmpreinte:   ssh.FingerprintSHA256(cle),
	}}, nil
}

// nomBorne returns a user name typed by a client, fit for the journal:
// control characters removed, at most 64 characters.
func nomBorne(s string) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, s)
	if r := []rune(s); len(r) > 64 {
		s = string(r[:63]) + "…"
	}
	return s
}

// verifierCle returns active user nom of whom cle is a current key.
func (s *Serveur) verifierCle(ctx context.Context, nom string, cle ssh.PublicKey) (int64, error) {
	nom = strings.TrimSpace(nom)
	if nom == "" {
		return 0, errRefus
	}
	var id int64
	err := s.d.DB.QueryRowContext(ctx, `SELECT id FROM utilisateurs WHERE actif = 1
		AND (lower(identifiant) = lower(?) OR lower(email) = lower(?))`, nom, nom).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errRefus
	}
	if err != nil {
		return 0, err
	}
	if ok, err := s.cleEnCours(ctx, id, cle); err != nil || !ok {
		return 0, errors.Join(errRefus, err)
	}
	return id, nil
}

// cleEnCours says whether cle is a non-removed key of the user.
func (s *Serveur) cleEnCours(ctx context.Context, utilisateurID int64, cle ssh.PublicKey) (bool, error) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT cle FROM cles_ssh WHERE utilisateur_id = ? AND empreinte = ? AND retiree_le IS NULL`,
		utilisateurID, ssh.FingerprintSHA256(cle))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var texte string
		if err := rows.Scan(&texte); err != nil {
			return false, err
		}
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(texte))
		if err == nil && bytes.Equal(pub.Marshal(), cle.Marshal()) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// cleActive says whether the fingerprint is still a current key of the
// user.
func (s *Serveur) cleActive(ctx context.Context, utilisateurID int64, empreinte string) (bool, error) {
	var n int
	err := s.d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cles_ssh WHERE utilisateur_id = ? AND empreinte = ? AND retiree_le IS NULL`,
		utilisateurID, empreinte).Scan(&n)
	return n > 0, err
}

// utilisateur rereads the user, their rights and their language; nil if
// they do not exist or are no longer active.
func (s *Serveur) utilisateur(ctx context.Context, id int64) (*app.Utilisateur, string, error) {
	u := &app.Utilisateur{ID: id}
	var langue string
	err := s.d.DB.QueryRowContext(ctx, `SELECT nom, email, role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = utilisateurs.id), tous_sites, langue FROM utilisateurs WHERE id = ? AND actif = 1`, id).
		Scan(&u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &langue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if u.TousSites || u.EstAdmin() {
		return u, langue, nil
	}
	rows, err := s.d.DB.QueryContext(ctx, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, id)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var site int64
		if err := rows.Scan(&site); err != nil {
			return nil, "", err
		}
		u.Sites = append(u.Sites, site)
	}
	return u, langue, rows.Err()
}
