package systeme

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

const (
	fichierParefeu  = "etc/relais/parefeu.nft"
	interfaceWifi   = "wlan0"        // Wi‑Fi de gestion
	reseauWifi      = "10.42.0.0/24" // ses clients
	interfaceTunnel = "relais0"      // tunnel WireGuard vers le hub
	// Tunnels d'administration posés hors de Relais (wg0…) : leurs
	// adresses ne sont pas dans les réseaux privés, SSH y reste ouvert.
	tunnelsAdmin = "wg*"
)

// horsInternet : destinations que le Wi‑Fi de gestion n'atteint pas à
// travers le boîtier (réseaux privés, donc celui du client, liaison
// locale, CGNAT, multidiffusion, réservé).
var horsInternet = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3",
}

// reglesParefeu rend la table inet relais complète. Le fichier la crée,
// la supprime puis la recrée : nft -f l'applique d'un bloc, sans toucher
// aux autres tables (NetworkManager, Docker…). Une politique drop dans
// une table suffit à jeter le paquet, quoi qu'acceptent les autres.
func reglesParefeu(v validee) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	b.WriteString(enTete)
	w("table inet relais")
	w("delete table inet relais")
	w("table inet relais {")
	ensemble(&b, "prives4", "ipv4_addr", v.prives4)
	ensemble(&b, "prives6", "ipv6_addr", v.prives6)
	w("")
	w("\tchain input {")
	w("\t\ttype filter hook input priority filter; policy drop;")
	w("\t\tiif \"lo\" accept")
	w("\t\tct state established,related accept")
	w("\t\tct state invalid drop")
	w("\t\ticmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit, nd-router-advert } ip6 hoplimit 255 accept")
	w("\t\tudp sport 67 udp dport 68 accept")
	w("\t\tip6 saddr fe80::/10 udp sport 547 udp dport 546 accept")
	w("\t\t# Wi‑Fi de gestion (%s) : tout.", reseauWifi)
	w("\t\tiifname %q accept", interfaceWifi)
	w("\t\t# Tunnel vers le hub : SSH seulement.")
	w("\t\tiifname %q tcp dport 22 accept", interfaceTunnel)
	w("\t\tiifname %q drop", interfaceTunnel)
	w("\t\t# Tunnels d'administration : SSH.")
	w("\t\tiifname %q tcp dport 22 accept", tunnelsAdmin)
	w("\t\t# Réseau client (eth0, VLAN) : depuis les réseaux privés seulement.")
	for _, f := range []string{"ip saddr @prives4", "ip6 saddr @prives6"} {
		icmp := "icmp"
		if strings.HasPrefix(f, "ip6") {
			icmp = "icmpv6"
		}
		w("\t\t%s %s type echo-request limit rate 10/second accept", f, icmp)
		w("\t\t%s tcp dport { 22, 8069 } accept", f)
		w("\t\t%s udp dport 69 accept", f)
		if v.WebReseauClient == "technicien" {
			w("\t\t%s tcp dport { 80, 443 } accept", f)
		}
	}
	w("\t}")
	w("")
	w("\tchain forward {")
	w("\t\t# Le Wi‑Fi de gestion sort sur internet, rien d'autre : ni le réseau")
	w("\t\t# du client ni les tunnels, et rien n'entre vers ses appareils.")
	w("\t\ttype filter hook forward priority filter; policy drop;")
	w("\t\tct state invalid drop")
	w("\t\tct state established,related accept")
	w("\t\toifname %q drop", interfaceTunnel)
	w("\t\toifname %q drop", tunnelsAdmin)
	w("\t\tiifname %q oifname != %q ip saddr %s ip daddr != { %s } accept", interfaceWifi, interfaceWifi, reseauWifi, strings.Join(horsInternet, ", "))
	w("\t}")
	w("")
	w("\tchain output {")
	w("\t\ttype filter hook output priority filter; policy accept;")
	w("\t}")
	w("}")
	return b.String()
}

func ensemble(b *strings.Builder, nom, typ string, pp []netip.Prefix) {
	el := make([]string, len(pp))
	for i, p := range pp {
		el[i] = p.String()
	}
	fmt.Fprintf(b, "\tset %s {\n\t\ttype %s\n\t\tflags interval\n\t\telements = { %s }\n\t}\n",
		nom, typ, strings.Join(el, ", "))
}

// appliquerParefeu charge les règles à chaque demande : la table, perdue
// au redémarrage, est toujours rechargée. De nouvelles règles sont d'abord
// vérifiées par nft -c sur un fichier temporaire, puis renommées sur
// parefeu.nft : un fichier refusé ne remplace jamais la dernière demande
// acceptée, que relais-parefeu rejoue au démarrage. Il est gardé en
// parefeu.nft.refuse pour le diagnostic.
func appliquerParefeu(ctx context.Context, x Executeur, racine string, v validee) error {
	contenu := []byte(reglesParefeu(v))
	chemin := filepath.Join(racine, fichierParefeu)
	if !identique(chemin, contenu, 0o644) {
		if err := os.MkdirAll(filepath.Dir(chemin), 0o755); err != nil {
			return err
		}
		if err := garderAvant(chemin); err != nil {
			return err
		}
		tmp, err := temporaire(chemin, contenu, 0o644)
		if err != nil {
			return err
		}
		if _, err := x.Lancer(ctx, "nft", "-c", "-f", tmp); err != nil {
			os.Rename(tmp, chemin+".refuse")
			return fmt.Errorf("pare-feu refusé : %w", err)
		}
		if err := os.Rename(tmp, chemin); err != nil {
			os.Remove(tmp) // notre propre fichier temporaire, jamais rien d'autre
			return err
		}
	}
	if _, err := x.Lancer(ctx, "nft", "-f", chemin); err != nil {
		return fmt.Errorf("pare-feu refusé : %w", err)
	}
	return nil
}
