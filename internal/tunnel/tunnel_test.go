package tunnel

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// depsTunnel rend des dépendances de test avec le tunnel configuré : port
// UDP tiré par le système, point d'accès d'exemple.
func depsTunnel(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	d.Cfg.WGEndpoint = "hub.example.test:51820"
	d.Cfg.WGPort = 0
	return d
}

// demarrer monte le tunnel du hub sur d, arrêté à la fin du test.
func demarrer(t *testing.T, d *app.Deps, agents http.Handler) *Tunnel {
	t.Helper()
	tun, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Tunnel = tun
	ctx, arreter := context.WithCancel(context.Background())
	t.Cleanup(func() {
		arreter()
		tun.attendreArret()
	})
	if err := tun.Demarrer(ctx, agents); err != nil {
		t.Fatal(err)
	}
	return tun
}

// pair est un boîtier de test : wireguard-go sur netstack, sans privilège.
type pair struct {
	cle    string // clé publique, base64
	privee *ecdh.PrivateKey
	net    *netstack.Net
	ip     netip.Addr
	dev    *device.Device
	http   *http.Client
}

// nouveauPair monte un pair de test d'adresse ip qui joint le hub tun.
func nouveauPair(t *testing.T, tun *Tunnel, ip netip.Addr) *pair {
	t.Helper()
	privee, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return nouveauPairCle(t, tun, ip, privee)
}

// nouveauPairCle monte un pair de test de clé privee : un boîtier
// reconfiguré garde sa clé et change d'adresse.
func nouveauPairCle(t *testing.T, tun *Tunnel, ip netip.Addr, privee *ecdh.PrivateKey) *pair {
	t.Helper()
	pubHub, err := base64.StdEncoding.DecodeString(tun.ClePublique())
	if err != nil {
		t.Fatal(err)
	}
	tdev, tnet, err := netstack.CreateNetTUN([]netip.Addr{ip}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tdev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	conf := fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=0.0.0.0/0\n",
		hex.EncodeToString(privee.Bytes()), hex.EncodeToString(pubHub), tun.portUDP())
	if err := dev.IpcSet(conf); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	return &pair{
		cle:    base64.StdEncoding.EncodeToString(privee.PublicKey().Bytes()),
		privee: privee,
		net:    tnet,
		ip:     ip,
		dev:    dev,
		http: &http.Client{
			Timeout:   3 * time.Second,
			Transport: &http.Transport{DialContext: tnet.DialContext, DisableKeepAlives: true},
		},
	}
}

// get lit url par la pile du pair.
func (p *pair) get(url string) (string, error) {
	res, err := p.http.Get(url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return string(b), err
}

// echo répond « tunnel=<ViaTunnel> <IP source> ».
var echo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	hote, _, _ := net.SplitHostPort(r.RemoteAddr)
	fmt.Fprintf(w, "tunnel=%v %s", ViaTunnel(r.Context()), hote)
})

func TestAgentParLeTunnel(t *testing.T) {
	d := depsTunnel(t)
	tun := demarrer(t, d, echo)
	if !tun.Actif() {
		t.Fatal("tunnel inactif après Demarrer")
	}
	ip := netip.MustParseAddr("10.77.0.2")
	p := nouveauPair(t, tun, ip)
	if err := tun.AjouterPair(context.Background(), 1, p.cle, ip); err != nil {
		t.Fatal(err)
	}
	corps, err := p.get("http://10.77.0.1:8444/agent/v1")
	if err != nil {
		t.Fatal(err)
	}
	if corps != "tunnel=true 10.77.0.2" {
		t.Fatalf("réponse = %q", corps)
	}
}

func TestRetirerPair(t *testing.T) {
	d := depsTunnel(t)
	tun := demarrer(t, d, echo)
	ip := netip.MustParseAddr("10.77.0.2")
	p := nouveauPair(t, tun, ip)
	ctx := context.Background()
	if err := tun.AjouterPair(ctx, 1, p.cle, ip); err != nil {
		t.Fatal(err)
	}
	if _, err := p.get("http://10.77.0.1:8444/agent/v1"); err != nil {
		t.Fatal(err)
	}
	if err := tun.RetirerPair(ctx, 1); err != nil {
		t.Fatal(err)
	}
	p.http.Timeout = 700 * time.Millisecond
	if corps, err := p.get("http://10.77.0.1:8444/agent/v1"); err == nil {
		t.Fatalf("requête aboutie après RetirerPair : %q", corps)
	}
}

func TestInactifSansPointAcces(t *testing.T) {
	d := apptest.Deps(t)
	tun := demarrer(t, d, echo)
	if tun.Actif() {
		t.Fatal("tunnel actif sans RELAIS_WG_ENDPOINT")
	}
	if tun.portUDP() != 0 {
		t.Fatalf("socket UDP ouverte sur le port %d", tun.portUDP())
	}
	if err := tun.AjouterPair(context.Background(), 1, "", netip.MustParseAddr("10.77.0.2")); err != ErrInactif {
		t.Fatalf("AjouterPair = %v, ErrInactif attendue", err)
	}
}

func TestCleHubStable(t *testing.T) {
	d := depsTunnel(t)
	ctx, arreter := context.WithCancel(context.Background())
	premier, _ := New(d)
	if err := premier.Demarrer(ctx, echo); err != nil {
		t.Fatal(err)
	}
	cle := premier.ClePublique()
	arreter()
	premier.attendreArret()

	second := demarrer(t, d, echo)
	if second.ClePublique() != cle || cle == "" {
		t.Fatalf("clé publique %q puis %q", cle, second.ClePublique())
	}
	var valeur []byte
	var chiffre bool
	if err := d.DB.QueryRow(`SELECT valeur, chiffre FROM reglages WHERE cle = 'wg_cle_privee'`).Scan(&valeur, &chiffre); err != nil {
		t.Fatal(err)
	}
	clair, err := d.Cles.Ouvrir(valeur)
	if !chiffre || err != nil {
		t.Fatalf("clé privée non scellée (chiffre=%v, %v)", chiffre, err)
	}
	if bytes.Contains(valeur, clair) {
		t.Fatal("clé privée en clair dans la base")
	}
}

func TestAttribuerIP(t *testing.T) {
	d := apptest.Deps(t)
	tun, _ := New(d)
	ctx := context.Background()
	attribuer := func() (netip.Addr, error) {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return tun.AttribuerIP(ctx, tx)
	}
	if ip, err := attribuer(); err != nil || ip.String() != "10.77.0.2" {
		t.Fatalf("première IP = %v, %v ; 10.77.0.2 attendue", ip, err)
	}
	// .2 a servi à un boîtier depuis retiré, .3 est l'IP cible d'un autre.
	if _, err := d.DB.Exec(`INSERT INTO boitier_ips (boitier_id, ip, du, au) VALUES (9, '10.77.0.2', 1, 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, ip_tunnel_cible) VALUES ('Relais-01', '10.88.0.9', '10.77.0.3')`); err != nil {
		t.Fatal(err)
	}
	if ip, err := attribuer(); err != nil || ip.String() != "10.77.0.4" {
		t.Fatalf("IP = %v, %v ; 10.77.0.4 attendue", ip, err)
	}
	// /29 : .2 à .6, tous pris.
	if err := ecrireTexte(ctx, d.DB, cleReseau, "10.77.0.0/29"); err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"10.77.0.4", "10.77.0.5", "10.77.0.6"} {
		if _, err := d.DB.Exec(`INSERT INTO boitier_ips (boitier_id, ip, du) VALUES (9, ?, 1)`, ip); err != nil {
			t.Fatal(err)
		}
	}
	if ip, err := attribuer(); !errors.Is(err, ErrReseauPlein) {
		t.Fatalf("réseau plein : %v, %v", ip, err)
	}
}

func TestEtatPairs(t *testing.T) {
	d := depsTunnel(t)
	tun := demarrer(t, d, echo)
	ip := netip.MustParseAddr("10.77.0.2")
	p := nouveauPair(t, tun, ip)
	if err := tun.AjouterPair(context.Background(), 7, p.cle, ip); err != nil {
		t.Fatal(err)
	}
	if _, err := p.get("http://10.77.0.1:8444/agent/v1"); err != nil {
		t.Fatal(err)
	}
	e, ok := tun.EtatPairs()[7]
	if !ok || e.DernierHandshake.IsZero() || e.Recus == 0 || e.Emis == 0 {
		t.Fatalf("état du pair = %+v, %v", e, ok)
	}
}

func TestSourceAdmise(t *testing.T) {
	hors := context.Background()
	par := AvecViaTunnel(hors)
	for _, c := range []struct {
		nom       string
		ctx       context.Context
		distante  string
		ip, cible string
		admise    bool
		adresse   string
	}{
		{"hors tunnel, adresse quelconque", hors, "192.0.2.10:5000", "10.77.0.2", "", true, "192.0.2.10"},
		{"tunnel, IP du boîtier", par, "10.77.0.2:40000", "10.77.0.2", "", true, "10.77.0.2"},
		{"tunnel, IP cible (renumérotation)", par, "10.78.0.2:40000", "10.77.0.2", "10.78.0.2", true, "10.78.0.2"},
		{"tunnel, IPv4 dans IPv6", par, "[::ffff:10.77.0.2]:40000", "10.77.0.2", "", true, "10.77.0.2"},
		{"tunnel, IP d'un autre boîtier", par, "10.77.0.3:40000", "10.77.0.2", "", false, "10.77.0.3"},
		{"tunnel, boîtier sans IP", par, "10.77.0.3:40000", "", "", false, "10.77.0.3"},
		{"tunnel, adresse illisible", par, "illisible", "10.77.0.2", "", false, "invalid IP"},
	} {
		a, ok := SourceAdmise(c.ctx, c.distante, c.ip, c.cible)
		if ok != c.admise || a.String() != c.adresse {
			t.Errorf("%s : %v %s, attendu %v %s", c.nom, ok, a, c.admise, c.adresse)
		}
	}
}
