package app

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/depotapt"
)

// ChargerConfig reads the hub configuration from the environment (env is
// os.Getenv in production). The master key is mandatory, through
// RELAIS_MASTER_KEY or RELAIS_MASTER_KEY_FILE, never both.
func ChargerConfig(env func(string) string) (Config, error) {
	cfg := Config{
		Ecoute:         valeur(env, "RELAIS_LISTEN", ":8470"),
		EcouteAgents:   valeur(env, "RELAIS_AGENT_LISTEN", ":8444"),
		Donnees:        valeur(env, "RELAIS_DATA_DIR", "/data"),
		URLAgent:       valeur(env, "RELAIS_AGENT_URL", "http://relais-hub:8444/agent/v1"),
		Sauvegardes:    valeur(env, "RELAIS_BACKUP_DIR", "/backup"),
		URLOUI:         valeur(env, "RELAIS_OUI_URL", "https://standards-oui.ieee.org/oui/oui.csv"),
		CookieSecure:   true,
		TailleMaxEnvoi: 4294967296,
		WGPort:         51820,
		SSHListen:      ":2222",
		AuditStdout:    true,
	}
	if v := env("RELAIS_AUDIT_STDOUT"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("RELAIS_AUDIT_STDOUT=%q: true or false expected", v)
		}
		cfg.AuditStdout = b
	}
	if v := env("RELAIS_COOKIE_SECURE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("RELAIS_COOKIE_SECURE=%q : true ou false attendu", v)
		}
		cfg.CookieSecure = b
	}
	if v := env("RELAIS_MAX_UPLOAD"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("RELAIS_MAX_UPLOAD=%q : nombre d'octets attendu", v)
		}
		cfg.TailleMaxEnvoi = n
	}
	if v := env("RELAIS_TRUSTED_PROXIES"); v != "" {
		for _, champ := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			p, err := netip.ParsePrefix(champ)
			if err != nil {
				a, errA := netip.ParseAddr(champ)
				if errA != nil {
					return Config{}, fmt.Errorf("RELAIS_TRUSTED_PROXIES=%q : %q n'est ni un CIDR ni une adresse", v, champ)
				}
				p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
			}
			cfg.ProxiesFiables = append(cfg.ProxiesFiables, p.Masked())
		}
	}
	if err := configJ2(env, &cfg); err != nil {
		return Config{}, err
	}
	if err := configScreen(env, &cfg); err != nil {
		return Config{}, err
	}
	if v := env("RELAIS_AGENT_APT_URL"); v != "" {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return Config{}, fmt.Errorf("RELAIS_AGENT_APT_URL=%q : URL https du dépôt APT attendue", v)
		}
		cfg.DepotAgent = strings.TrimRight(v, "/")
	}
	if v := env("RELAIS_AGENT_APT_KEY_FILE"); v != "" {
		b, err := os.ReadFile(v)
		if err == nil {
			_, err = depotapt.Cles(b)
		}
		if err != nil {
			return Config{}, fmt.Errorf("RELAIS_AGENT_APT_KEY_FILE=%q : %v", v, err)
		}
		cfg.ClesDepotAgent = b
	}
	switch v := env("RELAIS_SSH_LISTEN"); v {
	case "":
	case "off":
		cfg.SSHListen = ""
	default:
		_, port, err := net.SplitHostPort(v)
		if p, errP := strconv.Atoi(port); err != nil || errP != nil || p < 1 || p > 65535 {
			return Config{}, fmt.Errorf("RELAIS_SSH_LISTEN=%q : [hôte]:port attendu, comme :2222, ou off", v)
		}
		cfg.SSHListen = v
	}
	if v := env("RELAIS_SSH_HOST"); v != "" {
		hote, port, err := HoteSSH(v)
		if err != nil {
			return Config{}, fmt.Errorf("RELAIS_SSH_HOST=%q : nom ou adresse, port facultatif, attendu, comme ssh.relais.example.com:2522", v)
		}
		cfg.SSHHote, cfg.SSHPort = hote, port
	}

	cleEnv, cleFichier := env("RELAIS_MASTER_KEY"), env("RELAIS_MASTER_KEY_FILE")
	switch {
	case cleEnv == "" && cleFichier == "":
		return Config{}, errors.New("clé maîtresse absente : définir RELAIS_MASTER_KEY ou RELAIS_MASTER_KEY_FILE")
	case cleEnv != "" && cleFichier != "":
		return Config{}, errors.New("RELAIS_MASTER_KEY et RELAIS_MASTER_KEY_FILE sont définies : une seule des deux")
	}
	cle, source, err := chiffrement.ChargerCle(cleEnv, cleFichier)
	if err != nil {
		return Config{}, fmt.Errorf("clé maîtresse (RELAIS_MASTER_KEY) : %w", err)
	}
	cfg.Cle, cfg.SourceCle, cfg.FichierCle = cle, source, cleFichier
	return cfg, nil
}

// configJ2 reads the public URL, the WebAuthn RP ID, the tunnel and the
// host's networks. RELAIS_PUBLIC_URL alone is enough: the fallback link
// (https only) and the tunnel endpoint (its host, port RELAIS_WG_PORT)
// follow from it unless set; RELAIS_WG_ENDPOINT=off disables the tunnel.
func configJ2(env func(string) string, cfg *Config) error {
	// Only an explicit RELAIS_PUBLIC_URL stands in for the settings below.
	explicite := ""
	if v := env("RELAIS_PUBLIC_URL"); v != "" {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("RELAIS_PUBLIC_URL=%q : URL http(s) attendue, comme https://relais.example.com", v)
		}
		cfg.URLPublique = u.Scheme + "://" + u.Host
		explicite = u.Hostname()
		// The fallback link goes through the same proxy as the browsers;
		// over http the agents are served on their own port, not here.
		if u.Scheme == "https" && env("RELAIS_AGENT_URL") == "" {
			cfg.URLAgent = cfg.URLPublique + "/agent/v1"
		}
	} else if u, err := url.Parse(cfg.URLAgent); err == nil && u.Scheme == "https" && u.Host != "" {
		cfg.URLPublique = "https://" + u.Host
	}
	cfg.RPID = env("RELAIS_WEBAUTHN_RP_ID")
	if cfg.RPID == "" && cfg.URLPublique != "" {
		u, _ := url.Parse(cfg.URLPublique)
		cfg.RPID = u.Hostname()
	}
	if v := env("RELAIS_WG_PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("RELAIS_WG_PORT=%q : port UDP de 1 à 65535 attendu", v)
		}
		cfg.WGPort = p
	}
	switch v := env("RELAIS_WG_ENDPOINT"); v {
	case "off":
	case "":
		if explicite != "" {
			cfg.WGEndpoint = net.JoinHostPort(explicite, strconv.Itoa(cfg.WGPort))
		}
	default:
		hote, port, err := net.SplitHostPort(v)
		if p, errP := strconv.Atoi(port); err != nil || hote == "" || errP != nil || p < 1 || p > 65535 {
			return fmt.Errorf("RELAIS_WG_ENDPOINT=%q : hôte:port attendu, comme hub.example.com:51820, ou off", v)
		}
		cfg.WGEndpoint = v
	}
	if v := env("RELAIS_HOST_NETWORKS"); v != "" {
		for _, champ := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			p, err := netip.ParsePrefix(champ)
			if err != nil || p.Masked() != p {
				return fmt.Errorf("RELAIS_HOST_NETWORKS=%q : %q n'est pas une adresse de réseau CIDR", v, champ)
			}
			cfg.ReseauxHote = append(cfg.ReseauxHote, p)
		}
	}
	return nil
}

// configScreen reads the sockets of relais-screen: both absolute paths,
// the proxy next to the screen socket by default.
func configScreen(env func(string) string, cfg *Config) error {
	socket := env("RELAIS_SCREEN_SOCKET")
	if socket == "" {
		return nil
	}
	proxy := valeur(env, "RELAIS_SCREEN_PROXY", filepath.Join(filepath.Dir(socket), "proxy.sock"))
	for k, v := range map[string]string{"RELAIS_SCREEN_SOCKET": socket, "RELAIS_SCREEN_PROXY": proxy} {
		if !filepath.IsAbs(v) || filepath.Clean(v) != v {
			return fmt.Errorf("%s=%q: absolute path expected, like /run/relais-screen/screen.sock", k, v)
		}
	}
	cfg.ScreenSocket, cfg.ScreenProxy = socket, proxy
	return nil
}

// HoteSSH splits "host", "host:port", "IPv6 address" or
// "[IPv6 address]:port".
func HoteSSH(v string) (hote, port string, err error) {
	hote = v
	if h, p, errS := net.SplitHostPort(v); errS == nil {
		if n, errP := strconv.Atoi(p); errP != nil || n < 1 || n > 65535 {
			return "", "", errors.New("port")
		}
		hote, port = h, p
	} else if strings.HasPrefix(v, "[") || strings.Count(v, ":") == 1 {
		return "", "", errS
	} else if strings.Contains(v, ":") {
		if _, errA := netip.ParseAddr(v); errA != nil {
			return "", "", errA
		}
	}
	if hote == "" || strings.ContainsAny(hote, " \t/@[]") {
		return "", "", errors.New("hôte")
	}
	return hote, port, nil
}

func valeur(env func(string) string, cle, defaut string) string {
	if v := env(cle); v != "" {
		return v
	}
	return defaut
}
