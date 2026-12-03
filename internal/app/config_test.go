package app

import (
	"encoding/base64"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var cleB64 = base64.StdEncoding.EncodeToString([]byte("relais-cle-de-test-32-octets-ok!"))

// envDe rend une fonction d'environnement lue dans m, qui note les noms lus.
func envDe(m map[string]string, lus *[]string) func(string) string {
	return func(k string) string {
		if lus != nil {
			*lus = append(*lus, k)
		}
		return m[k]
	}
}

func TestConfigSansCle(t *testing.T) {
	_, err := ChargerConfig(envDe(map[string]string{}, nil))
	if err == nil || !strings.Contains(err.Error(), "RELAIS_MASTER_KEY") {
		t.Fatalf("erreur %v, attendu une erreur mentionnant RELAIS_MASTER_KEY", err)
	}
}

func TestConfigDeuxSources(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "cle")
	if err := os.WriteFile(chemin, []byte(cleB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ChargerConfig(envDe(map[string]string{
		"RELAIS_MASTER_KEY":      cleB64,
		"RELAIS_MASTER_KEY_FILE": chemin,
	}, nil))
	if err == nil {
		t.Fatal("deux sources de clé acceptées")
	}
}

func TestConfigCleFichier(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "cle")
	if err := os.WriteFile(chemin, []byte(cleB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY_FILE": chemin}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SourceCle != "fichier" {
		t.Fatalf("SourceCle = %q", cfg.SourceCle)
	}
	if len(cfg.Cle) != 32 {
		t.Fatalf("clé de %d octets", len(cfg.Cle))
	}
}

func TestConfigDefauts(t *testing.T) {
	var lus []string
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64}, &lus))
	if err != nil {
		t.Fatal(err)
	}
	attendu := Config{
		Ecoute:         ":8470",
		EcouteAgents:   ":8444",
		Donnees:        "/data",
		URLAgent:       "http://relais-hub:8444/agent/v1",
		CookieSecure:   true,
		TailleMaxEnvoi: 4294967296,
		SourceCle:      "env",
	}
	cle := cfg.Cle
	cfg.Cle = nil
	if !reflect.DeepEqual(cfg, attendu) {
		t.Fatalf("config %+v\nattendu %+v", cfg, attendu)
	}
	if string(cle) != "relais-cle-de-test-32-octets-ok!" {
		t.Fatal("clé mal décodée")
	}
	for _, k := range lus {
		if k == "RELAIS_DEMO" {
			t.Fatal("RELAIS_DEMO est lu")
		}
	}
}

func TestConfigValeursInvalides(t *testing.T) {
	for k, v := range map[string]string{
		"RELAIS_COOKIE_SECURE":   "peut-être",
		"RELAIS_MAX_UPLOAD":      "4 Go",
		"RELAIS_TRUSTED_PROXIES": "10.0.0.0/8, traefik",
	} {
		_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, k: v}, nil))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q : erreur %v", k, v, err)
		}
	}
}

func TestConfigProxiesFiables(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_TRUSTED_PROXIES": " 203.0.113.0/24, 2001:db8::/32 198.51.100.4"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	attendu := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("198.51.100.4/32")}
	if !reflect.DeepEqual(cfg.ProxiesFiables, attendu) {
		t.Fatalf("proxies %v", cfg.ProxiesFiables)
	}
}
