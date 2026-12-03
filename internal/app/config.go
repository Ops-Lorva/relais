package app

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/chiffrement"
)

// ChargerConfig lit la configuration du hub dans l'environnement (env est
// os.Getenv en production). La clé maîtresse est obligatoire, par
// RELAIS_MASTER_KEY ou RELAIS_MASTER_KEY_FILE, jamais les deux.
func ChargerConfig(env func(string) string) (Config, error) {
	cfg := Config{
		Ecoute:         valeur(env, "RELAIS_LISTEN", ":8470"),
		EcouteAgents:   valeur(env, "RELAIS_AGENT_LISTEN", ":8444"),
		Donnees:        valeur(env, "RELAIS_DATA_DIR", "/data"),
		URLAgent:       valeur(env, "RELAIS_AGENT_URL", "http://relais-hub:8444/agent/v1"),
		CookieSecure:   true,
		TailleMaxEnvoi: 4294967296,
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
	cfg.Cle, cfg.SourceCle = cle, source
	return cfg, nil
}

func valeur(env func(string) string, cle, defaut string) string {
	if v := env(cle); v != "" {
		return v
	}
	return defaut
}
