package configs

import (
	"os"
	"strings"
	"testing"
)

// TestMasquageIOS : lignes IOS réelles anonymisées (adresses RFC 5737) ;
// chaque secret est remplacé par Masque, le reste de la ligne reste.
func TestMasquageIOS(t *testing.T) {
	for _, c := range []struct{ ligne, attendu string }{
		// enable secret 5/8/9, enable password
		{"enable secret 5 $1$mERr$hx5rVt7rPNoS4wqbXKX7m0", "enable secret 5 " + Masque},
		{"enable secret 8 $8$dsYGNam3K1SIJO$7nv/35M/qr6t.dVc7UY9zrJDWRVqncHub1PE9UlMQFs", "enable secret 8 " + Masque},
		{"enable secret 9 $9$nhEmQVczB7dqsO$X.HsgL6x1il0RxkOSSvyQYwucySCt7qFm4v7pqCxkKM", "enable secret 9 " + Masque},
		{"enable algorithm-type scrypt secret Cl@ir-Enable", "enable algorithm-type scrypt secret " + Masque},
		{"enable secret level 15 5 $1$abcd$EfGhIjKlMn", "enable secret level 15 5 " + Masque},
		{"enable password 7 0822455D0A16", "enable password 7 " + Masque},
		{"enable password cisco123", "enable password " + Masque},
		// username … secret / password
		{"username admin privilege 15 secret 9 $9$2MJBozw/9R3UsU$Wn0nMNq.2u0Z7JmYLqVrM3Kp4YqzO0", "username admin privilege 15 secret 9 " + Masque},
		{"username ops secret 5 $1$Zx9q$3cT2N0wLzM", "username ops secret 5 " + Masque},
		{"username secours privilege 15 password 0 Secours-2026", "username secours privilege 15 password 0 " + Masque},
		{"username backup algorithm-type sha256 secret Sauvegarde!", "username backup algorithm-type sha256 secret " + Masque},
		// lignes vty
		{" password 7 094F471A1A0A", " password 7 " + Masque},
		{" password Vty-Clair", " password " + Masque},
		// snmp-server community / host / user v3
		{"snmp-server community Pr1v-RO RO 10", "snmp-server community " + Masque + " RO 10"},
		{"snmp-server community Pr1v-RW RW", "snmp-server community " + Masque + " RW"},
		{"snmp-server host 192.0.2.50 version 2c Pr1v-RO", "snmp-server host 192.0.2.50 version 2c " + Masque},
		{"snmp-server host 192.0.2.51 informs version 2c Pr1v-RO udp-port 162", "snmp-server host 192.0.2.51 informs version 2c " + Masque + " udp-port 162"},
		{"snmp-server host 192.0.2.52 Pr1v-v1", "snmp-server host 192.0.2.52 " + Masque},
		{"snmp-server host 192.0.2.53 version 3 priv supervision", "snmp-server host 192.0.2.53 version 3 priv supervision"},
		{"snmp-server user supervision GRP-RO v3 auth sha Auth-Pass1 priv aes 128 Priv-Pass1", "snmp-server user supervision GRP-RO v3 auth sha " + Masque + " priv aes 128 " + Masque},
		{"snmp-server user mon GRP v3 auth md5 AuthMd5 priv des PrivDes", "snmp-server user mon GRP v3 auth md5 " + Masque + " priv des " + Masque},
		{"snmp-server user mon GRP v3 auth sha AuthSha priv 3des Priv3des", "snmp-server user mon GRP v3 auth sha " + Masque + " priv 3des " + Masque},
		// crypto isakmp key, pre-shared-key
		{"crypto isakmp key 0 Cle-IKE-Site address 198.51.100.7", "crypto isakmp key 0 " + Masque + " address 198.51.100.7"},
		{"crypto isakmp key Cle-IKE address 0.0.0.0 0.0.0.0", "crypto isakmp key " + Masque + " address 0.0.0.0 0.0.0.0"},
		{" key Groupe-Client", " key " + Masque},
		{"  pre-shared-key local Cle-Locale", "  pre-shared-key local " + Masque},
		{"  pre-shared-key remote Cle-Distante", "  pre-shared-key remote " + Masque},
		{"  pre-shared-key Cle-Symetrique", "  pre-shared-key " + Masque},
		{"  pre-shared-key 6 Cle-Chiffree", "  pre-shared-key 6 " + Masque},
		{" pre-shared-key address 198.51.100.9 key Cle-Pair", " pre-shared-key address 198.51.100.9 key " + Masque},
		// key-string (key chain, HSRP/VRRP)
		{"  key-string 7 070C285F4D06", "  key-string 7 " + Masque},
		{"  key-string Chaine-Clair", "  key-string " + Masque},
		{" standby 1 authentication md5 key-string 7 1511021F0725", " standby 1 authentication md5 key-string 7 " + Masque},
		{" vrrp 2 authentication md5 key-string Vrrp-Clair", " vrrp 2 authentication md5 key-string " + Masque},
		// tacacs / radius
		{"tacacs-server key 7 104D000A0618", "tacacs-server key 7 " + Masque},
		{"tacacs-server host 192.0.2.60 key Tacacs-Clair", "tacacs-server host 192.0.2.60 key " + Masque},
		{" key 7 0205085A0F1B", " key 7 " + Masque},
		{"radius-server host 192.0.2.61 auth-port 1645 acct-port 1646 key Radius-Clair", "radius-server host 192.0.2.61 auth-port 1645 acct-port 1646 key " + Masque},
		{"radius-server key 0 Radius-Global", "radius-server key 0 " + Masque},
		{" server-private 192.0.2.62 key 7 0822455D0A16", " server-private 192.0.2.62 key 7 " + Masque},
		// OSPF / BGP md5, NTP
		{" ip ospf message-digest-key 1 md5 7 0822455D0A16", " ip ospf message-digest-key 1 md5 7 " + Masque},
		{" ip ospf message-digest-key 2 md5 Ospf-Clair", " ip ospf message-digest-key 2 md5 " + Masque},
		{" ip ospf authentication-key 7 045802150C2E", " ip ospf authentication-key 7 " + Masque},
		{" ip ospf authentication-key Ospf-Simple", " ip ospf authentication-key " + Masque},
		{" neighbor 198.51.100.1 password 7 0822455D0A16", " neighbor 198.51.100.1 password 7 " + Masque},
		{" neighbor 198.51.100.2 password Bgp-Clair", " neighbor 198.51.100.2 password " + Masque},
		{"ntp authentication-key 1 md5 Ntp-Clair 7", "ntp authentication-key 1 md5 " + Masque + " 7"},
		// divers
		{" ppp chap password 7 13061E010803", " ppp chap password 7 " + Masque},
		{"key config-key password-encrypt Cle-Maitre", "key config-key password-encrypt " + Masque},
		// clé maître (red team J6) : toutes les formes de key config-key
		{"key config-key password-encryption Cle-Maitre", "key config-key password-encryption " + Masque},
		{"key config-key 1 Cle-Maitre", "key config-key 1 " + Masque},
		{"key config-key Cle-Maitre", "key config-key " + Masque},
		{" isis password Isis-Clair", " isis password " + Masque},
		{" ip authentication key-chain EIGRP", " ip authentication key-chain EIGRP"},
		// sans secret : inchangées
		{"service password-encryption", "service password-encryption"},
		{"hostname sw-etage2", "hostname sw-etage2"},
		{"key chain OSPF-CHAINE", "key chain OSPF-CHAINE"},
		{" key 1", " key 1"},
		{" hash sha", " hash sha"},
		{"crypto ipsec transform-set TS esp-aes esp-sha-hmac", "crypto ipsec transform-set TS esp-aes esp-sha-hmac"},
		{"interface GigabitEthernet1/0/1", "interface GigabitEthernet1/0/1"},
		{" description Uplink vers 192.0.2.1", " description Uplink vers 192.0.2.1"},
		{"security passwords min-length 10", "security passwords min-length 10"},
		{"", ""},
	} {
		if got := MasquerLigne(c.ligne); got != c.attendu {
			t.Errorf("MasquerLigne(%q)\n = %q\nattendu %q", c.ligne, got, c.attendu)
		}
	}
}

// TestMasquageFichier : la configuration d'essai complète ne garde aucun
// des secrets qu'elle porte, et garde ses lignes.
func TestMasquageFichier(t *testing.T) {
	brut, err := os.ReadFile("testdata/sw-etage2-running.txt")
	if err != nil {
		t.Fatal(err)
	}
	m := Masquer(string(brut))
	for _, secret := range secretsEssai {
		if strings.Contains(m, secret) {
			t.Errorf("secret %q resté en clair", secret)
		}
	}
	if strings.Count(m, "\n") != strings.Count(string(brut), "\n") || !strings.Contains(m, "hostname sw-etage2") {
		t.Fatal("lignes perdues au masquage")
	}
}

// secretsEssai : les secrets de testdata/sw-etage2-running.txt.
var secretsEssai = []string{
	"$9$nhEmQVczB7dqsO", "0822455D0A16", "Secours-2026", "Pr1v-RO", "Pr1v-RW", "Auth-Pass1", "Priv-Pass1",
	"Cle-IKE-Site", "070C285F4D06", "104D000A0618", "Radius-Clair", "Ospf-Clair", "Bgp-Clair", "094F471A1A0A",
}
