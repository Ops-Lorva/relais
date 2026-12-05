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

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

const (
	// reseauTunnelDefaut sert tant que le réglage tunnel_reseau est absent ;
	// la première adresse (.1) est réservée au hub.
	reseauTunnelDefaut = "10.77.0.0/24"

	// tailleMaxDemande borne le corps de POST /api/v1/pairing.
	tailleMaxDemande = 4 << 10

	// Limite de débit de l'appairage, par adresse source.
	appairagesParFenetre = 10
	fenetreAppairage     = time.Minute
	// adressesSuiviesMax borne la mémoire du limiteur : au-delà, les
	// nouvelles adresses sont refusées jusqu'à expiration des fenêtres.
	adressesSuiviesMax = 10000
)

var (
	errCodeRefuse   = errors.New("code refusé")
	errReseauPlein  = errors.New("réseau du tunnel plein")
	errReseauTunnel = errors.New("réseau du tunnel invalide")
)

// appairage sert POST /api/v1/pairing.
func (p *Passerelle) appairage(w http.ResponseWriter, r *http.Request) {
	source := app.CleLimite(app.AdresseClient(r, p.d.Cfg.ProxiesFiables))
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
		repondreErreur(w, http.StatusForbidden, "code refusé")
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

// appairer consomme le code et crée le boîtier, en une transaction : un
// code ne sert qu'une fois même sous demandes simultanées.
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

	var nom string
	var siteID sql.NullInt64
	err = tx.QueryRowContext(ctx,
		`SELECT nom, site_id FROM codes_appairage WHERE code_hash = ? AND utilise_le IS NULL AND expire_le > ?`,
		codeHash, maintenant).Scan(&nom, &siteID)
	if errors.Is(err, sql.ErrNoRows) {
		return rep, errCodeRefuse
	}
	if err != nil {
		return rep, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE codes_appairage SET utilise_le = ? WHERE code_hash = ? AND utilise_le IS NULL`, maintenant, codeHash)
	if err != nil {
		return rep, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return rep, errCodeRefuse
	}
	// Code sans site : le boîtier arrive au site par défaut.
	if !siteID.Valid {
		if id, err := store.SiteParDefaut(ctx, tx); err == nil {
			siteID = sql.NullInt64{Int64: id, Valid: true}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return rep, err
		}
	}

	// Tunnel actif : il attribue l'adresse ; sinon, comportement du J1.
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
		`INSERT INTO boitiers (nom, site_id, ip_tunnel, jeton_hash, cle_wg, version_agent, nom_hote, cree_le) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nom, siteID, ip.String(), store.HashJeton(jeton), dem.CleWGPublique, dem.VersionAgent, dem.NomHote, maintenant)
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

	// Après la transaction : la base n'a qu'une connexion.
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

// configTunnel déclare le pair du boîtier appairé et complète la réponse
// de sa configuration de tunnel. Un échec est seulement logué : le boîtier
// est appairé et joint le hub par l'URL de secours ; il recevra sa
// configuration à sa connexion.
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
	// Le boîtier part avec la configuration de la version courante : à sa
	// connexion, le hub n'a rien à lui renvoyer (pas de message tunnel ni
	// de reconnexion).
	if _, err := p.d.DB.ExecContext(ctx, `UPDATE boitiers SET tunnel_version = ? WHERE id = ?`, cfg.Version, rep.BoitierID); err != nil {
		log.Printf("passerelle: version de tunnel de %s : %v", rep.Nom, err)
	}
}

// reseauTunnel lit le réglage tunnel_reseau, ou le réseau par défaut.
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

// ipLibre rend la première adresse du réseau, à partir de .2, qu'aucun
// boîtier n'a jamais reçue (révoqués compris : une adresse ne resert pas).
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
	// .0 = réseau, .1 = hub, dernière = diffusion.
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

// demandeValide borne les champs libres envoyés par le boîtier.
func demandeValide(d agentproto.DemandeAppairage) bool {
	if d.Code == "" || len(d.Code) > 64 || len(d.NomHote) > 253 || len(d.VersionAgent) > 64 || len(d.Arch) > 32 {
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

// nouveauJeton rend un jeton d'agent : 32 octets aléatoires en base64url.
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

// limiteur compte les demandes par adresse sur une fenêtre fixe.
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
