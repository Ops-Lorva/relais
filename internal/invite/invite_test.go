package invite

import (
	"strings"
	"testing"
)

// TestInviteIOS : la dernière ligne non vide, invite IOS en mode
// utilisateur, privilégié ou de configuration, donne le nom d'hôte ;
// bannière et retours chariot avant elle ne gênent pas.
func TestInviteIOS(t *testing.T) {
	for _, c := range []struct{ texte, nom string }{
		{"sw-acces-01>", "sw-acces-01"},
		{"sw-acces-01#", "sw-acces-01"},
		{"sw-acces-01# ", "sw-acces-01"},
		{"sw(config-if)#", "sw"},
		{"rt.sud_01-a(config-router-af)#", "rt.sud_01-a"},
		{"rt.sud-01(config-router-af)#", "rt.sud-01"},
		{"\r\n\r\nAcces reserve au personnel autorise\r\n\r\nsw-acces-01>", "sw-acces-01"},
		{"show clock\r\n*10:00:00.000 UTC Mon Dec 1 2026\r\nsw-acces-01#", "sw-acces-01"},
		{"sw-acces-01#\r\n\r\n", "sw-acces-01"},
		{"\rsw-acces-01>", "sw-acces-01"},
		{"Press RETURN to get started!\r\n\r\n\r\nSW1>\r\n", "SW1"},
		{strings.Repeat("a", 63) + "#", strings.Repeat("a", 63)},
	} {
		nom, ok := Lire([]byte(c.texte))
		if c.nom == "" {
			if ok {
				t.Errorf("Lire(%q) = %q, attendu un refus", c.texte, nom)
			}
			continue
		}
		if !ok || nom != c.nom {
			t.Errorf("Lire(%q) = %q %v, attendu %q", c.texte, nom, ok, c.nom)
		}
	}
}

// TestInviteRefus : rien n'est lu sur une demande d'identifiant, une
// invite ROMMON ou de chargeur, un shell Unix, une ligne démesurée, des
// octets de contrôle, ni sur une invite suivie de texte.
func TestInviteRefus(t *testing.T) {
	for _, texte := range []string{
		"", "\r\n", "   ",
		"User Access Verification\r\n\r\nUsername:", "Username: ",
		"Password:", "Password: ",
		"rommon 1 >", "switch:", "switch: ",
		"root@pi:~#", "user@h:~$", "pi@relais:~ $",
		strings.Repeat("a", 4096) + "#",
		strings.Repeat("a", 4095) + "\n",
		"sw\x07#", "\x1b[0msw#", "sw\x00#", "sw\x1b#",
		"sw-acces-01#show running-config",
		"sw-acces-01#\r\nBuilding configuration...",
		"sw-acces-01$", "sw-acces-01", "-sw#", ".sw#", "(config)#", ">", "#",
		"sw(Config)#", "sw(config if)#",
	} {
		if nom, ok := Lire([]byte(texte)); ok {
			t.Errorf("Lire(%q) = %q, attendu un refus", texte, nom)
		}
	}
}

// TestInviteHostile : un nom qui porterait du HTML, des guillemets ou
// dépasserait 63 caractères n'est jamais rendu ; Propre applique la même
// règle à un nom venu d'ailleurs (ligne hostname d'une configuration).
func TestInviteHostile(t *testing.T) {
	for _, texte := range []string{
		"<img src=x>#", "a\"b#", "a'b#", "a<b>#", "a&b#", "a/b#", "../../x#", "a b#", "é#",
		strings.Repeat("a", 64) + "#", strings.Repeat("a", 64) + "(config)#",
	} {
		if nom, ok := Lire([]byte(texte)); ok {
			t.Errorf("Lire(%q) = %q, attendu un refus", texte, nom)
		}
	}
	for _, c := range []struct{ s, nom string }{
		{"sw-acces-01", "sw-acces-01"},
		{" sw-acces-01\r", "sw-acces-01"},
		{"rt.sud-01", "rt.sud-01"},
		{strings.Repeat("a", 63), strings.Repeat("a", 63)},
		{strings.Repeat("a", 64), ""},
		{"../../x<y>", ""}, {"..", ""}, {".cache", ""}, {"-x", ""}, {"a/b", ""}, {"a\\b", ""},
		{"<img src=x>", ""}, {"a\"b", ""}, {"a b", ""}, {"", ""}, {"a\x00", ""}, {"é", ""},
	} {
		nom, ok := Propre(c.s)
		if ok != (c.nom != "") || nom != c.nom {
			t.Errorf("Propre(%q) = %q %v, attendu %q", c.s, nom, ok, c.nom)
		}
	}
}
