package passerelle

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

const (
	// reseauTunnelDefaut serves as long as the tunnel_reseau setting is
	// absent; the first address (.1) is reserved for the hub.
	reseauTunnelDefaut = "10.77.0.0/24"

	// tailleMaxDemande bounds the body of POST /api/v1/pairing.
	tailleMaxDemande = 4 << 10

	// Pairing rate limit, per source address.
	appairagesParFenetre = 10
	fenetreAppairage     = time.Minute
	// adressesSuiviesMax bounds the limiter's memory: beyond it, new
	// addresses are refused until the windows expire.
	adressesSuiviesMax = 10000
)

var (
	errCodeRefuse = errors.New("code refusé")
	// errCodeLite, errCodeFull: the code is for an agent of the other mode;
	// the message reaches the agent's operator.
	errCodeLite     = errors.New("this pairing code is for a lite agent (install-lite.sh)")
	errCodeFull     = errors.New("this pairing code is for a box with the full agent, not a lite agent")
	errReseauPlein  = errors.New("réseau du tunnel plein")
	errReseauTunnel = errors.New("réseau du tunnel invalide")
)

// appairage serves POST /api/v1/pairing.
func (p *Passerelle) appairage(w http.ResponseWriter, r *http.Request) {
	client := app.AdresseClient(r, p.d.Cfg.ProxiesFiables)
	source := app.CleLimite(client)
	if !p.limiteur.autoriser(source, p.maintenant()) {
		repondreErreur(w, http.StatusTooManyRequests, "trop de demandes")
		return
	}
	var dem agentproto.DemandeAppairage
	r.Body = http.MaxBytesReader(w, r.Body, tailleMaxDemande)
	if err := json.NewDecoder(r.Body).Decode(&dem); err != nil || !demandeValide(dem) {
		repondreErreur(w, http.StatusBadRequest, "demande invalide")
		return
	}

	rep, err := p.appairer(r.Context(), dem)
	switch {
	case errors.Is(err, errCodeRefuse):
		// Bounded per address: a code-guessing attempt does not fill the journal.
		if _, err := journal.EcrireEchec(r.Context(), p.d.DB, nil, "", nil, "gateway.audit.pairing_refused",
			client+" · "+nomBorne(dem.NomHote), source); err != nil {
			log.Printf("passerelle: journal : %v", err)
		}
		repondreErreur(w, http.StatusForbidden, "code refusé")
		return
	case errors.Is(err, errCodeLite), errors.Is(err, errCodeFull):
		repondreErreur(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, errReseauPlein):
		log.Printf("passerelle: appairage impossible : %v", err)
		repondreErreur(w, http.StatusServiceUnavailable, "réseau du tunnel plein")
		return
	case err != nil:
		log.Printf("passerelle: appairage : %v", err)
		repondreErreur(w, http.StatusInternalServerError, "erreur interne")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(rep)
}

// nomBorne returns a name announced by a box fit for the journal: at most
// 64 printable characters.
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

// appairer consumes the code and creates the box, in one transaction: a
// code only serves once even under simultaneous requests.
func (p *Passerelle) appairer(ctx context.Context, dem agentproto.DemandeAppairage) (agentproto.ReponseAppairage, error) {
	var rep agentproto.ReponseAppairage
	maintenant := p.maintenant().Unix()
	codeHash := store.HashJeton(agentproto.NormaliserCode(dem.Code))

	reseau, err := p.reseauTunnel(ctx)
	if err != nil {
		return rep, err
	}
	jeton, err := nouveauJeton()
	if err != nil {
		return rep, err
	}

	tx, err := p.d.DB.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()

	var nom, mode string
	var siteID sql.NullInt64
	err = tx.QueryRowContext(ctx,
		`SELECT nom, site_id, mode FROM codes_appairage WHERE code_hash = ? AND utilise_le IS NULL AND expire_le > ?`,
		codeHash, maintenant).Scan(&nom, &siteID, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return rep, errCodeRefuse
	}
	if err != nil {
		return rep, err
	}
	// A code is for one mode: refused to the other, without consuming it.
	if mode != dem.Mode {
		tx.Rollback()
		refus := errCodeFull
		if mode == agentproto.ModeLite {
			refus = errCodeLite
		}
		detail := strings.TrimSpace(dem.NomHote + " " + dem.Mode)
		if err := journal.Ecrire(ctx, p.d.DB, nil, nom, nil, "gateway.audit.pairing_mode_refused", detail); err != nil {
			log.Printf("passerelle: journal : %v", err)
		}
		return rep, refus
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE codes_appairage SET utilise_le = ? WHERE code_hash = ? AND utilise_le IS NULL`, maintenant, codeHash)
	if err != nil {
		return rep, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return rep, errCodeRefuse
	}
	// Code without a site: the box arrives at the default site.
	if !siteID.Valid {
		if id, err := store.SiteParDefaut(ctx, tx); err == nil {
			siteID = sql.NullInt64{Int64: id, Valid: true}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return rep, err
		}
	}

	// Tunnel active: it assigns the address; otherwise, J1 behaviour.
	actif := p.d.Tunnel != nil && p.d.Tunnel.Actif()
	var ip netip.Addr
	if actif {
		ip, err = p.d.Tunnel.AttribuerIP(ctx, tx)
		if errors.Is(err, tunnel.ErrReseauPlein) {
			err = fmt.Errorf("%w : %w", errReseauPlein, err)
		}
	} else {
		ip, err = ipLibre(ctx, tx, reseau)
	}
	if err != nil {
		return rep, err
	}
	res, err = tx.ExecContext(ctx,
		`INSERT INTO boitiers (nom, site_id, ip_tunnel, jeton_hash, cle_wg, version_agent, nom_hote, mode, cree_le) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nom, siteID, ip.String(), store.HashJeton(jeton), dem.CleWGPublique, dem.VersionAgent, dem.NomHote, dem.Mode, maintenant)
	if err != nil {
		return rep, fmt.Errorf("création du boîtier %q : %w", nom, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return rep, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (?, ?, ?)`, id, siteID, maintenant); err != nil {
		return rep, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE codes_appairage SET boitier_id = ? WHERE code_hash = ?`, id, codeHash); err != nil {
		return rep, err
	}
	if err := tx.Commit(); err != nil {
		return rep, err
	}

	// After the transaction: the database has only one connection.
	detail := strings.TrimSpace(dem.NomHote + " " + dem.Arch + " " + dem.VersionAgent)
	if err := journal.Ecrire(ctx, p.d.DB, nil, nom, &id, "gateway.audit.paired", detail); err != nil {
		log.Printf("passerelle: journal : %v", err)
	}
	p.publier(evenements.BoitierAppaire, id, nom)

	rep = agentproto.ReponseAppairage{
		BoitierID:    id,
		Nom:          nom,
		JetonAgent:   jeton,
		IPTunnel:     ip.String(),
		ReseauTunnel: reseau.String(),
		URLAgent:     p.d.Cfg.URLAgent,
		URLSecours:   p.d.Cfg.URLAgent,
		WireGuard:    nil,
	}
	if actif && dem.CleWGPublique != "" {
		p.configTunnel(ctx, &rep, dem.CleWGPublique, ip)
	}
	return rep, nil
}

// configTunnel declares the paired box's peer and completes the response
// with its tunnel configuration. A failure is only logged: the box is
// paired and reaches the hub through the fallback URL; it will receive
// its configuration at its connection.
func (p *Passerelle) configTunnel(ctx context.Context, rep *agentproto.ReponseAppairage, cle string, ip netip.Addr) {
	if err := p.d.Tunnel.AjouterPair(ctx, rep.BoitierID, cle, ip); err != nil {
		log.Printf("passerelle: pair WireGuard de %s : %v", rep.Nom, err)
		return
	}
	cfg, err := p.d.Tunnel.ConfigBoitier(ctx, rep.BoitierID)
	if err != nil {
		log.Printf("passerelle: configuration de tunnel de %s : %v", rep.Nom, err)
		return
	}
	rep.ReseauTunnel = cfg.Reseau
	rep.URLAgent = cfg.URLAgent
	rep.WireGuard = &cfg.WireGuard
	// The box leaves with the configuration of the current version: at its
	// connection, the hub has nothing to send it again (no tunnel message nor
	// reconnection).
	if _, err := p.d.DB.ExecContext(ctx, `UPDATE boitiers SET tunnel_version = ? WHERE id = ?`, cfg.Version, rep.BoitierID); err != nil {
		log.Printf("passerelle: version de tunnel de %s : %v", rep.Nom, err)
	}
}

// reseauTunnel reads the tunnel_reseau setting, or the default network.
func (p *Passerelle) reseauTunnel(ctx context.Context) (netip.Prefix, error) {
	valeur, _, err := store.LireReglage(ctx, p.d.DB, "tunnel_reseau")
	if err != nil {
		return netip.Prefix{}, err
	}
	texte := strings.TrimSpace(string(valeur))
	if texte == "" {
		texte = reseauTunnelDefaut
	}
	reseau, err := netip.ParsePrefix(texte)
	if err != nil || !reseau.Addr().Is4() || reseau.Bits() > 30 {
		return netip.Prefix{}, fmt.Errorf("%w : %q", errReseauTunnel, texte)
	}
	return reseau.Masked(), nil
}

// ipLibre returns the first address of the network, from .2, that no box
// has ever received (revoked ones included: an address is not reused).
func ipLibre(ctx context.Context, tx *sql.Tx, reseau netip.Prefix) (netip.Addr, error) {
	lignes, err := tx.QueryContext(ctx, `SELECT ip_tunnel FROM boitiers WHERE ip_tunnel IS NOT NULL`)
	if err != nil {
		return netip.Addr{}, err
	}
	prises := map[netip.Addr]bool{}
	for lignes.Next() {
		var s string
		if err := lignes.Scan(&s); err != nil {
			lignes.Close()
			return netip.Addr{}, err
		}
		if a, err := netip.ParseAddr(s); err == nil {
			prises[a] = true
		}
	}
	lignes.Close()
	if err := lignes.Err(); err != nil {
		return netip.Addr{}, err
	}

	base := reseau.Addr().As4()
	debut := binary.BigEndian.Uint32(base[:])
	taille := uint32(1) << (32 - reseau.Bits())
	// .0 = network, .1 = hub, last = broadcast.
	for i := uint32(2); i < taille-1; i++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], debut+i)
		a := netip.AddrFrom4(b)
		if !prises[a] {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w : %s", errReseauPlein, reseau)
}

// demandeValide bounds the free fields sent by the box.
func demandeValide(d agentproto.DemandeAppairage) bool {
	if d.Code == "" || len(d.Code) > 64 || len(d.NomHote) > 253 || len(d.VersionAgent) > 64 || len(d.Arch) > 32 {
		return false
	}
	if d.Mode != "" && d.Mode != agentproto.ModeLite {
		return false
	}
	if d.CleWGPublique != "" {
		cle, err := base64.StdEncoding.DecodeString(d.CleWGPublique)
		if err != nil || len(cle) != 32 {
			return false
		}
	}
	return true
}

// nouveauJeton returns an agent token: 32 random bytes in base64url.
func nouveauJeton() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func repondreErreur(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"erreur": message})
}

// limiteur counts the requests per address over a fixed window.
type limiteur struct {
	mu       sync.Mutex
	max      int
	fenetre  time.Duration
	adresses map[string]*compteur
}

type compteur struct {
	debut time.Time
	n     int
}

func nouveauLimiteur(max int, fenetre time.Duration) *limiteur {
	return &limiteur{max: max, fenetre: fenetre, adresses: map[string]*compteur{}}
}

func (l *limiteur) autoriser(adresse string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.adresses[adresse]
	if c == nil || maintenant.Sub(c.debut) >= l.fenetre {
		if c == nil && len(l.adresses) >= adressesSuiviesMax {
			l.purger(maintenant)
			if len(l.adresses) >= adressesSuiviesMax {
				return false
			}
		}
		l.adresses[adresse] = &compteur{debut: maintenant, n: 1}
		return true
	}
	if c.n >= l.max {
		return false
	}
	c.n++
	return true
}

func (l *limiteur) purger(maintenant time.Time) {
	for a, c := range l.adresses {
		if maintenant.Sub(c.debut) >= l.fenetre {
			delete(l.adresses, a)
		}
	}
}
