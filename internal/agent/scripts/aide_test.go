package scripts

import (
	"bufio"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agent/fenetres"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// demanderAide passes an aide.* operation on the socket; returns the
// output, the end (nil: introduction refused).
func demanderAide(t *testing.T, socket string, q trameSocket) (string, *trameSocket) {
	t.Helper()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	json.NewEncoder(c).Encode(q)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	var sortie strings.Builder
	for {
		var f trameSocket
		if err := lireTrame(r, &f); err != nil {
			return sortie.String(), nil
		}
		switch {
		case f.Fin:
			return sortie.String(), &f
		case f.Erreur != "":
			return sortie.String(), nil
		}
		sortie.Write(f.D)
	}
}

// TestJetonExecution: an execution's token opens the aide.* operations
// as many times as needed while it runs, and only for it: neither before
// its executor, nor after its end, nor with another identifier, nor from
// a process outside its unit; the execution is found by its token, with
// its connection.
func TestJetonExecution(t *testing.T) {
	m, sd, srv := bancSocket(t)
	srv.aide = aide.Nouveau(aide.Composants{Dossier: t.TempDir()})
	socket := sd.socket
	ipVers := func(id, jeton string) *trameSocket {
		out, fin := demanderAide(t, socket, trameSocket{Op: "aide.ip-vers", ID: id, Jeton: jeton, Aide: &aide.Requete{Args: []string{"127.0.0.1"}}})
		if fin != nil && fin.Code == 0 && out != "127.0.0.1\n" {
			t.Fatalf("ip-vers : %q", out)
		}
		return fin
	}

	// Before the executor: refused.
	srv.attendre(description{ID: "x-0"}, "jeton-0", func(int, []byte) {})
	if ipVers("x-0", "jeton-0") != nil {
		t.Fatal("admis avant l'exécuteur")
	}

	id := lancer(t, m, Demande{ID: "x-1", Slug: "reseau", Version: "1.0.0", Connexion: "ssh:192.0.2.1", Origine: agentproto.OrigineHub, Technicien: true})
	var jeton string
	for limite := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(sd.jetons, id+".jeton"))
		jeton = string(b)
		srv.mu.Lock()
		pris := srv.attentes[id] != nil && srv.attentes[id].prise
		srv.mu.Unlock()
		if jeton != "" && pris {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("exécuteur jamais présenté")
		}
	}
	for i := 0; i < 3; i++ {
		if f := ipVers(id, jeton); f == nil || f.Code != 0 {
			t.Fatalf("appel %d refusé : %+v", i, f)
		}
	}
	if f := ipVers("", jeton); f == nil || f.Code != 0 {
		t.Fatalf("sans identifiant (retrouvée par le jeton) : %+v", f)
	}
	// The execution's connection is known to the helper.
	if _, f := demanderAide(t, socket, trameSocket{Op: "aide.connect", ID: id, Jeton: jeton, Aide: &aide.Requete{}}); f == nil || f.Code != aide.CodeEchec || !strings.Contains(f.Erreur, "SSH") {
		t.Fatalf("connect : %+v", f)
	}
	for _, c := range []struct{ id, jeton string }{{id, "faux"}, {"x-0", jeton}, {id, ""}, {"x-0", "jeton-0"}} {
		if ipVers(c.id, c.jeton) != nil {
			t.Fatalf("%+v admis", c)
		}
	}
	// Operation without a body, or executor introduced a second time.
	if _, f := demanderAide(t, socket, trameSocket{Op: "aide.fin", ID: id, Jeton: jeton}); f != nil {
		t.Fatal("aide sans corps admise")
	}
	// Outside the execution's unit: refused.
	srv.pair = func(int, string) bool { return false }
	if ipVers(id, jeton) != nil {
		t.Fatal("admis hors de l'unité")
	}
	srv.pair = nil

	if err := m.Annuler(id); err != nil {
		t.Fatal(err)
	}
	suivre(t, m, id)
	if ipVers(id, jeton) != nil {
		t.Fatal("admis après la fin")
	}
}

// TestDansUnite: a process belongs to the execution only within its unit.
func TestDansUnite(t *testing.T) {
	dir := t.TempDir()
	ecrire := func(contenu string) string {
		p := filepath.Join(dir, "cgroup")
		os.WriteFile(p, []byte(contenu), 0o600)
		return p
	}
	for _, c := range []struct {
		cgroup, id string
		dedans     bool
	}{
		{"0::/system.slice/system-relais\\x2dscript.slice/relais-script@x-1.service\n", "x-1", true},
		{"0::/system.slice/system-relais\\x2dscript\\x2dreseau.slice/relais-script-reseau@x-1.service\n", "x-1", true},
		{"0::/system.slice/system-relais\\x2dscript.slice/relais-script@x-2.service\n", "x-1", false},
		{"0::/system.slice/system-relais\\x2dscript.slice/relais-script@x-10.service\n", "x-1", false},
		{"0::/system.slice/relais-agent.service\n", "x-1", false},
	} {
		if got := dansUniteDe(ecrire(c.cgroup), c.id); got != c.dedans {
			t.Errorf("%q %s : %v", c.cgroup, c.id, got)
		}
	}
	if dansUniteDe(filepath.Join(dir, "absent"), "x-1") {
		t.Error("cgroup illisible admis")
	}
}

// TestFenetreTFTPDeLExecution: an execution opens the TFTP drop window of
// its target (SSH connection) as soon as it starts; relais_ip_vers adds
// the given address to it; the end of the execution closes it (M2 of the
// v1 audit).
func TestFenetreTFTPDeLExecution(t *testing.T) {
	m, sd, srv := bancSocket(t)
	fen := fenetres.Nouvelles()
	srv.fenetres = fen
	srv.aide = aide.Nouveau(aide.Composants{Dossier: t.TempDir(), Fenetres: fen})
	cible, local := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("127.0.0.1")
	if _, ok := fen.Admettre(cible, time.Now()); ok {
		t.Fatal("fenêtre ouverte avant toute exécution")
	}
	id := lancer(t, m, Demande{ID: "x-1", Slug: "reseau", Version: "1.0.0", Connexion: "ssh:192.0.2.1", Origine: agentproto.OrigineHub, Technicien: true})
	if x, ok := fen.Admettre(cible, time.Now()); !ok || x != id {
		t.Fatalf("cible de l'exécution : %q %v", x, ok)
	}
	if _, ok := fen.Admettre(local, time.Now()); ok {
		t.Fatal("autre adresse admise")
	}
	var jeton string
	for limite := time.Now().Add(5 * time.Second); jeton == ""; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(sd.jetons, id+".jeton"))
		jeton = string(b)
		if time.Now().After(limite) {
			t.Fatal("jeton jamais déposé")
		}
	}
	for limite := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, f := demanderAide(t, sd.socket, trameSocket{Op: "aide.ip-vers", ID: id, Jeton: jeton, Aide: &aide.Requete{Args: []string{"127.0.0.1"}}}); f != nil && f.Code == 0 {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("ip-vers refusé")
		}
	}
	if x, ok := fen.Admettre(local, time.Now()); !ok || x != id {
		t.Fatalf("adresse de relais_ip_vers : %q %v", x, ok)
	}
	if err := m.Annuler(id); err != nil {
		t.Fatal(err)
	}
	suivre(t, m, id)
	if _, ok := fen.Admettre(cible, time.Now()); ok {
		t.Fatal("fenêtre ouverte après la fin")
	}
}

// TestDepotIntrusFaitEchouer (v1 acceptance test): an execution on the
// console whose drop without a known address comes from an address other
// than the one the script announces afterwards fails, with a message
// saying so, even if the script exits with 0.
func TestDepotIntrusFaitEchouer(t *testing.T) {
	m, _, srv := bancSocket(t)
	fen := fenetres.Nouvelles()
	srv.fenetres, m.fenetres = fen, fen
	intrus, equipement := netip.MustParseAddr("192.0.2.66"), netip.MustParseAddr("192.0.2.10")
	for _, c := range []struct {
		usurpe bool
		code   int
	}{{true, agentproto.CodeDepotRefuse}, {false, 0}} {
		id := lancer(t, m, Demande{ID: "x-" + map[bool]string{true: "u", false: "n"}[c.usurpe], Slug: "court", Version: "1.0.0",
			Connexion: "console:console1", Origine: agentproto.OrigineHub, Technicien: true})
		source := equipement
		if c.usurpe {
			source = intrus
		}
		a, ok := fen.AdmettreDepot(source, time.Now())
		if !ok || !a.SansAdresse || a.ID != id {
			t.Fatalf("admission : %+v %v", a, ok)
		}
		fen.Retenir(id, "sw-confg.retenu", source)
		fen.Ajouter(id, equipement)
		s := suivre(t, m, id)
		if s.fin.Code != c.code || (c.usurpe && s.fin.DerniereErreur != ErrDepotIntrus.Error()+" : 192.0.2.66") {
			t.Fatalf("usurpé %v : %+v", c.usurpe, s.fin)
		}
	}
}
