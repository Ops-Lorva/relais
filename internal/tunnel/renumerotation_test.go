package tunnel

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// parc is a test hub with paired boxes, each with its key.
type parc struct {
	d      *app.Deps
	tun    *Tunnel
	agents *apptest.FauxAgents
	admin  *app.Utilisateur
	cles   map[int64]*ecdh.PrivateKey
	ids    []int64
}

// nouveauParc pairs n boxes (Relais-01…) at 10.77.0.2… then starts the tunnel.
func nouveauParc(t *testing.T, n int) *parc {
	t.Helper()
	d := depsTunnel(t)
	res, err := d.DB.Exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('lea@example.test', 'Léa', 'admin', 'x', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := res.LastInsertId()
	pc := &parc{
		d:      d,
		agents: d.Agents.(*apptest.FauxAgents),
		admin:  &app.Utilisateur{ID: uid, Nom: "Léa", Role: "admin", TousSites: true},
		cles:   map[int64]*ecdh.PrivateKey{},
	}
	ip := netip.MustParseAddr("10.77.0.2")
	for i := 1; i <= n; i++ {
		cle, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		res, err := d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, cle_wg, cree_le) VALUES (?, ?, ?, 1)`,
			"Relais-0"+string(rune('0'+i)), ip.String(), base64.StdEncoding.EncodeToString(cle.PublicKey().Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if _, err := d.DB.Exec(`INSERT INTO boitier_ips (boitier_id, ip, reseau, du) VALUES (?, ?, '10.77.0.0/24', 1)`, id, ip.String()); err != nil {
			t.Fatal(err)
		}
		pc.cles[id] = cle
		pc.ids = append(pc.ids, id)
		ip = ip.Next()
	}
	pc.tun = demarrer(t, d, echo)
	return pc
}

// connecter simulates the box's connection from address ip.
func (pc *parc) connecter(id int64, ip netip.Addr) {
	pc.agents.Adresses[id] = ip
	pc.agents.Connecter(id)
}

// dernierTunnel returns the last tunnel message sent to the box.
func (pc *parc) dernierTunnel(t *testing.T, id int64) agentproto.Tunnel {
	t.Helper()
	var cfg agentproto.Tunnel
	trouve := false
	for _, e := range pc.agents.Envois() {
		if e.BoitierID == id && e.Message.Type == agentproto.TTunnel {
			if err := e.Message.Lire(&cfg); err != nil {
				t.Fatal(err)
			}
			trouve = true
		}
	}
	if !trouve {
		t.Fatalf("boîtier %d : aucun message tunnel", id)
	}
	return cfg
}

// basculer plays the end of a box's switchover: acknowledgement, tunnel
// brought up again with the new address and the same key, reconnection
// through the tunnel from the new address.
func (pc *parc) basculer(t *testing.T, id int64) *pair {
	t.Helper()
	cfg := pc.dernierTunnel(t, id)
	m, _ := agentproto.Nouveau(agentproto.TTunnelOK, agentproto.TunnelOK{Version: cfg.Version, IP: cfg.IP})
	pc.agents.Recevoir(id, m)
	ip := netip.MustParseAddr(cfg.IP)
	p := nouveauPairCle(t, pc.tun, ip, pc.cles[id])
	corps, err := p.get(cfg.URLAgent)
	if err != nil {
		t.Fatalf("boîtier %d par %s : %v", id, cfg.URLAgent, err)
	}
	if corps != "tunnel=true "+cfg.IP {
		t.Fatalf("boîtier %d : réponse %q", id, corps)
	}
	pc.connecter(id, ip)
	return p
}

// ips returns the box's ip_tunnel and ip_tunnel_cible.
func (pc *parc) ips(t *testing.T, id int64) (ip, cible string) {
	t.Helper()
	var c *string
	if err := pc.d.DB.QueryRow(`SELECT ip_tunnel, ip_tunnel_cible FROM boitiers WHERE id = ?`, id).Scan(&ip, &c); err != nil {
		t.Fatal(err)
	}
	if c != nil {
		cible = *c
	}
	return ip, cible
}

func TestRenumerotationEnLigne(t *testing.T) {
	pc := nouveauParc(t, 2)
	ctx := context.Background()
	evts := make(chan evenements.Evenement, 10)
	pc.d.Evenements.Abonner(func(e evenements.Evenement) { evts <- e })
	for i, id := range pc.ids {
		pc.connecter(id, netip.AddrFrom4([4]byte{10, 77, 0, byte(2 + i)}))
	}

	nouveau := netip.MustParsePrefix("10.88.0.0/24")
	if err := pc.tun.ChangerReseau(ctx, pc.admin, nouveau); err != nil {
		t.Fatal(err)
	}
	for _, id := range pc.ids {
		cfg := pc.dernierTunnel(t, id)
		if ip := netip.MustParseAddr(cfg.IP); !nouveau.Contains(ip) || cfg.Reseau != "10.88.0.0/24" {
			t.Fatalf("boîtier %d : configuration %+v", id, cfg)
		}
		if cfg.URLAgent != "http://10.88.0.1:8444/agent/v1" {
			t.Fatalf("url_agent = %q", cfg.URLAgent)
		}
	}
	e, err := pc.tun.Renumerotation(ctx)
	if err != nil || !e.EnCours || e.Total != 2 || e.Faits != 0 || len(e.Attente) != 2 || e.Ancien.String() != "10.77.0.0/24" || e.Nouveau != nouveau {
		t.Fatalf("état = %+v, %v", e, err)
	}

	premier := pc.ids[0]
	pc.basculer(t, premier)
	ip, cible := pc.ips(t, premier)
	if !nouveau.Contains(netip.MustParseAddr(ip)) || cible != "" {
		t.Fatalf("après bascule : ip_tunnel=%s cible=%q", ip, cible)
	}
	var fermees, ouvertes int
	pc.d.DB.QueryRow(`SELECT COUNT(*) FILTER (WHERE au IS NOT NULL AND ip = '10.77.0.2'), COUNT(*) FILTER (WHERE au IS NULL AND ip = ?) FROM boitier_ips WHERE boitier_id = ?`, ip, premier).Scan(&fermees, &ouvertes)
	if fermees != 1 || ouvertes != 1 {
		t.Fatalf("boitier_ips : %d ancienne(s) fermée(s), %d nouvelle(s) ouverte(s)", fermees, ouvertes)
	}
	if e, _ := pc.tun.Renumerotation(ctx); !e.EnCours || e.Faits != 1 {
		t.Fatalf("état après un boîtier = %+v", e)
	}

	dernier := pc.basculer(t, pc.ids[1])
	if _, ancien, _ := pc.tun.Reseaux(ctx); ancien != nil {
		t.Fatalf("ancien réseau %s encore là", ancien)
	}
	if e, _ := pc.tun.Renumerotation(ctx); e.EnCours {
		t.Fatalf("renumérotation encore en cours : %+v", e)
	}
	dernier.http.Timeout = 700 * time.Millisecond
	if _, err := dernier.get("http://10.77.0.1:8444/agent/v1"); err == nil {
		t.Fatal("l'ancienne adresse du hub répond encore")
	}
	var n int
	pc.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.tunnel_renumbered'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d ligne(s) de journal", n)
	}
	attendreEvenement(t, evts, evenements.TunnelRenumerote)
}

func attendreEvenement(t *testing.T, evts chan evenements.Evenement, type_ evenements.Type) {
	t.Helper()
	delai := time.After(2 * time.Second)
	for {
		select {
		case e := <-evts:
			if e.Type == type_ {
				return
			}
		case <-delai:
			t.Fatalf("événement %s non publié", type_)
		}
	}
}

func TestRenumerotationBoitierHorsLigne(t *testing.T) {
	pc := nouveauParc(t, 2)
	ctx := context.Background()
	enLigne, absent := pc.ids[0], pc.ids[1]
	pc.connecter(enLigne, netip.MustParseAddr("10.77.0.2"))
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.88.0.0/24")); err != nil {
		t.Fatal(err)
	}
	pc.basculer(t, enLigne)

	// The absent one still reaches the hub through the old network.
	ancienPair := nouveauPairCle(t, pc.tun, netip.MustParseAddr("10.77.0.3"), pc.cles[absent])
	if corps, err := ancienPair.get("http://10.77.0.1:8444/agent/v1"); err != nil || corps != "tunnel=true 10.77.0.3" {
		t.Fatalf("absent par l'ancien réseau : %q, %v", corps, err)
	}
	if e, _ := pc.tun.Renumerotation(ctx); !e.EnCours || e.Faits != 1 || len(e.Attente) != 1 || e.Attente[0] != "Relais-02" {
		t.Fatalf("état = %+v", e)
	}

	// At its connection, it receives its configuration and switches over.
	pc.connecter(absent, netip.MustParseAddr("10.77.0.3"))
	ancienPair.dev.Close()
	// WireGuard ignores an initiation received less than 20 ms after the
	// previous one from the same peer, and only retries after 5 s.
	time.Sleep(50 * time.Millisecond)
	pc.basculer(t, absent)
	if _, ancien, _ := pc.tun.Reseaux(ctx); ancien != nil {
		t.Fatalf("ancien réseau %s encore là", ancien)
	}
}

func TestRenumerotationRefuseeEnCours(t *testing.T) {
	pc := nouveauParc(t, 1)
	ctx := context.Background()
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.88.0.0/24")); err != nil {
		t.Fatal(err)
	}
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.89.0.0/24")); !errors.Is(err, ErrRenumerotationEnCours) {
		t.Fatalf("seconde renumérotation : %v", err)
	}
	if courant, _, _ := pc.tun.Reseaux(ctx); courant.String() != "10.88.0.0/24" {
		t.Fatalf("réseau courant %s", courant)
	}
}

func TestChangerReseauSansBoitier(t *testing.T) {
	pc := nouveauParc(t, 0)
	ctx := context.Background()
	avant, _ := lireVersion(ctx, pc.d.DB)
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.90.0.0/24")); err != nil {
		t.Fatal(err)
	}
	courant, ancien, _ := pc.tun.Reseaux(ctx)
	apres, _ := lireVersion(ctx, pc.d.DB)
	if courant.String() != "10.90.0.0/24" || ancien != nil || apres != avant+1 {
		t.Fatalf("réseau %s, ancien %v, version %d → %d", courant, ancien, avant, apres)
	}
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.90.0.0/15")); err == nil {
		t.Fatal("réseau invalide accepté")
	}
}

func TestConnexionEnRetardRecoitConfig(t *testing.T) {
	pc := nouveauParc(t, 1)
	id := pc.ids[0]
	pc.connecter(id, netip.MustParseAddr("192.0.2.10"))
	cfg := pc.dernierTunnel(t, id)
	if cfg.IP != "10.77.0.2" || cfg.WireGuard.ClePublique != pc.tun.ClePublique() || cfg.WireGuard.PointAcces != "hub.example.test" || cfg.WireGuard.Port != 51820 {
		t.Fatalf("configuration %+v", cfg)
	}
	m, _ := agentproto.Nouveau(agentproto.TTunnelOK, agentproto.TunnelOK{Version: cfg.Version, IP: cfg.IP})
	pc.agents.Recevoir(id, m)
	avant := len(pc.agents.Envois())
	pc.connecter(id, netip.MustParseAddr("10.77.0.2"))
	if len(pc.agents.Envois()) != avant {
		t.Fatal("configuration renvoyée à un boîtier à jour")
	}
}

func TestRevocationTermineRenumerotation(t *testing.T) {
	pc := nouveauParc(t, 1)
	ctx := context.Background()
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.88.0.0/24")); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.d.DB.Exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = ?`, pc.ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := pc.tun.RetirerPair(ctx, pc.ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, ancien, _ := pc.tun.Reseaux(ctx); ancien != nil {
		t.Fatalf("ancien réseau %s encore là après la révocation du dernier boîtier en attente", ancien)
	}
}
