package agentproto

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestLiteMessageAllowed: a lite box only serves the welcome, the streams
// and the tools; every message that changes the host or runs code on it
// is refused.
func TestLiteMessageAllowed(t *testing.T) {
	for _, typ := range []string{TBienvenue, TFluxOuvrir, TFluxTaille, TFluxFermer, TFluxBreak, TOutilLancer, TOutilArreter} {
		if !LiteMessageAllowed(typ) {
			t.Errorf("%s refused", typ)
		}
	}
	for _, typ := range []string{
		TReglages, TTunnel, TTechniciens, TFichierPreparer, TProfils, TProfilActiver, TProfilConfirmer, TClesSSH,
		TScripts, TExecutionLancer, TExecutionAnnuler, TClePublication, TMajAgent, TListerValeurs,
		TOperation, TOperationAnnuler, "", "unknown",
	} {
		if LiteMessageAllowed(typ) {
			t.Errorf("%q allowed", typ)
		}
	}
}

// TestLiteStreamAllowed: console and the SSH jump to the host's own sshd
// are refused; a shell, a tcp stream to a literal address (private or
// public) and a web screen on such an address are allowed.
func TestLiteStreamAllowed(t *testing.T) {
	allowed := []OuvrirFlux{
		{Type: TypeShell},
		{Type: TypeTCP, Cible: "192.168.1.10:22"},
		{Type: TypeTCP, Cible: "10.0.0.1:23"},
		{Type: TypeTCP, Cible: "[fd00::1]:22"},
		{Type: TypeTCP, Cible: "74.95.233.166:80"},
		{Type: TypeWeb, Cible: "http://74.95.233.166/"},
		{Type: TypeWeb, Cible: "http://192.168.1.10/"},
	}
	for _, o := range allowed {
		if !LiteStreamAllowed(o) {
			t.Errorf("%+v refused", o)
		}
	}
	refused := []OuvrirFlux{
		{Type: TypeConsole, Port: "console1"},
		{Type: TypeTCP, Cible: CibleSSH},
		{Type: TypeTCP, Cible: "127.0.0.1:27117"},
		{Type: TypeTCP, Cible: "printer.local:9100"},
		{Type: TypeWeb, Cible: "http://127.0.0.1:8443/"},
		{Type: "unknown"},
	}
	for _, o := range refused {
		if LiteStreamAllowed(o) {
			t.Errorf("%+v allowed", o)
		}
	}
}

func TestErrLiteRefused(t *testing.T) {
	if ErrLiteRefused == nil || !strings.Contains(ErrLiteRefused.Error(), ModeLite) {
		t.Fatalf("%v", ErrLiteRefused)
	}
	if !errors.Is(errors.Join(errors.New("x"), ErrLiteRefused), ErrLiteRefused) {
		t.Fatal("not comparable with errors.Is")
	}
}

// TestToolCapability: one capability per tool, "tool.<type>".
func TestToolCapability(t *testing.T) {
	for _, c := range []struct{ tool, want string }{
		{OutilPing, CapToolPing}, {OutilTraceroute, CapToolTraceroute}, {OutilDNS, CapToolDNS},
		{OutilScan, CapToolScan}, {OutilCapture, CapToolCapture},
	} {
		if got := ToolCapability(c.tool); got != c.want || !strings.HasPrefix(got, "tool.") {
			t.Errorf("%s: %q, want %q", c.tool, got, c.want)
		}
	}
}

// TestLiteFieldsOmitted: a full agent's bonjour and pairing request are
// serialised exactly as before (no mode, no capabilities), and an old
// JSON reads the same.
func TestLiteFieldsOmitted(t *testing.T) {
	b, err := json.Marshal(Bonjour{VersionProto: 1, VersionAgent: "1.3.0", NomHote: "relais-06", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"mode"`, `"capabilities"`} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s in %s", k, b)
		}
	}
	b, err = json.Marshal(DemandeAppairage{Code: "K7Q4", NomHote: "relais-06", CleWGPublique: "x", VersionAgent: "1.3.0", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"mode"`) {
		t.Errorf("mode in %s", b)
	}

	old := `{"version_proto":1,"version_agent":"1.2.0","nom_hote":"relais-06","arch":"arm64","etat":{"ports":[],"reseau":{"profil":"","adresses":[],"passerelle":"","voisin":null},"equipements":[]}}`
	var bj Bonjour
	if err := json.Unmarshal([]byte(old), &bj); err != nil {
		t.Fatal(err)
	}
	if bj.Mode != "" || bj.Capabilities != nil || bj.VersionAgent != "1.2.0" {
		t.Fatalf("%+v", bj)
	}
}

// TestLiteFieldsRoundTrip: a lite agent announces its mode and
// capabilities in bonjour, and its mode in the pairing request.
func TestLiteFieldsRoundTrip(t *testing.T) {
	in := Bonjour{VersionProto: 1, VersionAgent: "1.4.0", NomHote: "unifi", Mode: ModeLite, Capabilities: []string{CapShell, CapTCP, CapToolPing}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"mode":"lite"`) || !strings.Contains(string(b), `"capabilities":["shell","tcp","tool.ping"]`) {
		t.Fatalf("%s", b)
	}
	var out Bonjour
	if err := json.Unmarshal(b, &out); err != nil || out.Mode != ModeLite || !slices.Equal(out.Capabilities, in.Capabilities) {
		t.Fatalf("%+v %v", out, err)
	}
	d := DemandeAppairage{Code: "K7Q4", NomHote: "unifi", Mode: ModeLite}
	b, _ = json.Marshal(d)
	var d2 DemandeAppairage
	if err := json.Unmarshal(b, &d2); err != nil || !reflect.DeepEqual(d, d2) || !strings.Contains(string(b), `"mode":"lite"`) {
		t.Fatalf("%s %+v %v", b, d2, err)
	}
}
