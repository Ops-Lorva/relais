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
	interfaceWifi   = "wlan0"        // management Wi‑Fi
	reseauWifi      = "10.42.0.0/24" // its clients
	interfaceTunnel = "relais0"      // WireGuard tunnel to the hub
	// Administration tunnels set up outside Relais (wg0…): their addresses
	// are not in the private networks, SSH stays open on them.
	tunnelsAdmin = "wg*"
)

// horsInternet: destinations the management Wi‑Fi does not reach through
// the box (private networks, hence the client's, link-local, CGNAT,
// multicast, reserved).
var horsInternet = []string{
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3",
}

// reglesParefeu returns the complete inet relais table. The file creates
// it, deletes it then recreates it: nft -f applies it in one block,
// without touching the other tables (NetworkManager, Docker…). A drop
// policy in one table is enough to drop the packet, whatever the others
// accept.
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

// appliquerParefeu loads the rules at each request: the table, lost on
// reboot, is always reloaded. New rules are first checked by nft -c on a
// temporary file, then renamed over parefeu.nft: a refused file never
// replaces the last accepted request, which relais-parefeu replays at
// boot. It is kept as parefeu.nft.refuse for diagnosis.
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
			os.Remove(tmp) // our own temporary file, never anything else
			return err
		}
	}
	if _, err := x.Lancer(ctx, "nft", "-f", chemin); err != nil {
		return fmt.Errorf("pare-feu refusé : %w", err)
	}
	return nil
}
