package bastion

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
)

const (
	// essaisMax est le nombre d'échecs d'authentification permis à une
	// adresse (un /64 en IPv6) par fenêtre ; au-delà, ses connexions
	// sont fermées avant la poignée de main.
	essaisMax     = 20
	essaisFenetre = time.Minute
)

// Extensions des permissions d'une connexion authentifiée.
const (
	extUtilisateur = "relais-utilisateur"
	extEmpreinte   = "relais-empreinte"
)

var errRefus = errors.New("bastion: clé refusée")

// limiteur compte les échecs d'authentification par adresse sur une
// fenêtre glissante.
type limiteur struct {
	mu     sync.Mutex
	echecs map[string][]time.Time
}

// bloque dit si cle a épuisé ses essais.
func (l *limiteur) bloque(cle string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recents(cle, maintenant)) >= essaisMax
}

// noter compte un échec pour cle.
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

// recents rend, sous l.mu, les échecs de cle encore dans la fenêtre.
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

// cleAdresse rend la clé de comptage de l'adresse distante d'une connexion.
func cleAdresse(a net.Addr) string {
	return app.CleLimite(hote(a))
}

// hote rend l'IP d'une adresse de connexion, sans le port.
func hote(a net.Addr) string {
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}

// authentifier accepte la clé si elle est une clé en cours d'un compte
// actif désigné par son identifiant court ou son e-mail. Rien n'est mis
// en cache : un retrait vaut pour la connexion suivante.
func (s *Serveur) authentifier(c ssh.ConnMetadata, cle ssh.PublicKey) (*ssh.Permissions, error) {
	id, err := s.verifierCle(context.Background(), c.User(), cle)
	if err != nil {
		s.limite.noter(cleAdresse(c.RemoteAddr()), time.Now())
		return nil, errRefus
	}
	return &ssh.Permissions{Extensions: map[string]string{
		extUtilisateur: strconv.FormatInt(id, 10),
		extEmpreinte:   ssh.FingerprintSHA256(cle),
	}}, nil
}

// verifierCle rend l'utilisateur actif nom dont cle est une clé en cours.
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

// cleEnCours dit si cle est une clé non retirée de l'utilisateur.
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

// cleActive dit si l'empreinte est encore une clé en cours de l'utilisateur.
func (s *Serveur) cleActive(ctx context.Context, utilisateurID int64, empreinte string) (bool, error) {
	var n int
	err := s.d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cles_ssh WHERE utilisateur_id = ? AND empreinte = ? AND retiree_le IS NULL`,
		utilisateurID, empreinte).Scan(&n)
	return n > 0, err
}

// utilisateur relit l'utilisateur, ses droits et sa langue ; nil s'il
// n'existe pas ou n'est plus actif.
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
