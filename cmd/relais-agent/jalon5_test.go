package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestCommandesDuJalon5 : executer, aide et maj sont connues de l'aide ;
// executer exige un identifiant d'exécution valide, maj la sous-commande
// appliquer.
func TestCommandesDuJalon5(t *testing.T) {
	err := lancer([]string{"danser"}, &bytes.Buffer{}, t.TempDir())
	for _, c := range []string{"executer", "aide", "maj"} {
		if err == nil || !strings.Contains(err.Error(), c) {
			t.Errorf("%s absent de l'aide : %v", c, err)
		}
	}
	for _, c := range []struct {
		args    []string
		attendu string
	}{
		{[]string{"maj"}, "appliquer"},
		{[]string{"maj", "annuler"}, "appliquer"},
		{[]string{"maj", "accepter"}, "accepter <empreinte>"},
		{[]string{"maj", "accepter", "SHA256:a", "b"}, "accepter <empreinte>"},
		{[]string{"maj", "confiance", "en-trop"}, "maj confiance"},
		{[]string{"executer"}, "executer <id>"},
		{[]string{"executer", "../etat"}, "identifiant"},
		{[]string{"executer", "x-1", "en-trop"}, "executer <id>"},
		{[]string{"aide"}, "aide"},
		{[]string{"executions"}, "executions purger [<id>]"},
		{[]string{"executions", "vider"}, "executions purger [<id>]"},
		{[]string{"executions", "purger", "x-1", "en-trop"}, "executions purger [<id>]"},
		{[]string{"executions", "purger", "../etat"}, "invalide"},
	} {
		if err := lancer(c.args, &bytes.Buffer{}, t.TempDir()); err == nil || !strings.Contains(err.Error(), c.attendu) {
			t.Errorf("%v : %v, %q attendu", c.args, err, c.attendu)
		}
	}
}

func lireDeploy(t *testing.T, chemin string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../deploy", chemin))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestUniteScript : un script tourne sous relais-script, sans capacité ni
// port série, sans l'état de l'agent ni le tunnel, ne peut écrire que
// dans le dossier de son exécution, reçoit son jeton par LoadCredential
// et s'arrête de force 10 s après SIGTERM.
func TestUniteScript(t *testing.T) {
	service := filepath.Join("../../deploy", "systeme/relais-script@.service")
	for nom, attendu := range map[string]string{
		"User": "relais-script", "Group": "relais-script", "ExecStart": "/usr/bin/relais-agent executer %i",
		"NoNewPrivileges": "yes", "ProtectSystem": "strict", "ProtectHome": "yes", "PrivateTmp": "yes", "PrivateDevices": "yes",
		"CapabilityBoundingSet": "", "ReadWritePaths": "/var/lib/relais-script/executions/%i",
		"WorkingDirectory":          "/var/lib/relais-script/executions/%i",
		"LoadCredential":            "jeton:/var/lib/relais/executions/%i.jeton",
		"RestrictNetworkInterfaces": "~relais0", "KillMode": "control-group", "KillSignal": "SIGTERM", "TimeoutStopSec": "10s",
		"Environment": "PATH=/usr/lib/relais/aide:/usr/bin:/bin", "UMask": "0007",
		"StateDirectory": "relais-script/executions/%i", "StateDirectoryMode": "0700",
		// Dossier de travail retiré à la fin, en root (« + ») : le script
		// a pu y laisser des configurations et des secrets.
		"ExecStopPost": "+/usr/bin/relais-agent executions purger %i",
	} {
		if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-script@ %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, service, "AmbientCapabilities"); len(v) != 0 {
		t.Errorf("capacités ambiantes %q", v)
	}
	if v := directives(t, service, "SupplementaryGroups"); len(v) != 0 {
		t.Errorf("groupes supplémentaires %q", v)
	}
	if v := directives(t, service, "RuntimeMaxSec"); len(v) != 1 || v[0] == "" || v[0] == "infinity" {
		t.Errorf("RuntimeMaxSec %q", v)
	}
	inaccessible := strings.Fields(strings.Join(directives(t, service, "InaccessiblePaths"), " "))
	for _, p := range []string{"-/var/lib/relais", "-/run/relais", "-/srv/relais", "-/etc/relais"} {
		if !slices.Contains(inaccessible, p) {
			t.Errorf("InaccessiblePaths %q sans %s", inaccessible, p)
		}
	}

	agent := filepath.Join("../../deploy", "relais-agent.service")
	if v := directives(t, agent, "RuntimeDirectory"); len(v) != 1 || v[0] != "relais relais-script" {
		t.Errorf("relais-agent RuntimeDirectory %q", v)
	}
	if v := strings.Fields(strings.Join(directives(t, agent, "ReadWritePaths"), " ")); !slices.Contains(v, "-/var/lib/relais-script") {
		t.Errorf("relais-agent ReadWritePaths %q", v)
	}

	// polkit : relais démarre et arrête relais-script@*.service, rien
	// d'autre de systemd.
	regles := lireDeploy(t, "systeme/50-relais.rules")
	for _, m := range []string{`"org.freedesktop.systemd1.manage-units"`, `/^relais-script(-reseau)?@[a-z0-9][a-z0-9-]{0,62}\.service$/`, `verb === "start"`, `verb === "stop"`} {
		if !strings.Contains(regles, m) {
			t.Errorf("50-relais.rules sans %s", m)
		}
	}
	if strings.Contains(regles, "manage-unit-files") || strings.Contains(regles, `"restart"`) {
		t.Error("50-relais.rules accorde plus que start et stop")
	}
}

// TestUniteScriptReseau : relais-script-reseau@ est relais-script@ avec
// CAP_NET_RAW seulement (scripts « besoin: reseau »).
func TestUniteScriptReseau(t *testing.T) {
	base := filepath.Join("../../deploy", "systeme/relais-script@.service")
	reseau := filepath.Join("../../deploy", "systeme/relais-script-reseau@.service")
	for _, nom := range []string{"User", "Group", "ExecStart", "LoadCredential", "StateDirectory", "StateDirectoryMode", "WorkingDirectory",
		"ReadWritePaths", "InaccessiblePaths", "PrivateDevices", "RestrictNetworkInterfaces", "NoNewPrivileges", "ProtectSystem",
		"ProtectHome", "PrivateTmp", "RuntimeMaxSec", "KillMode", "KillSignal", "TimeoutStopSec", "UMask", "SupplementaryGroups",
		"PrivatePIDs", "ProtectProc", "ProcSubset", "Type", "ExecStopPost"} {
		if a, b := directives(t, base, nom), directives(t, reseau, nom); strings.Join(a, "|") != strings.Join(b, "|") {
			t.Errorf("%s : %q, %q dans relais-script@", nom, b, a)
		}
	}
	for nom, attendu := range map[string]string{"AmbientCapabilities": "CAP_NET_RAW", "CapabilityBoundingSet": "CAP_NET_RAW"} {
		if v := directives(t, reseau, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-script-reseau@ %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, reseau, "Environment"); !slices.Contains(v, "NMAP_PRIVILEGED=1") || !slices.Contains(v, "PATH=/usr/lib/relais/aide:/usr/bin:/bin") {
		t.Errorf("Environment %q", v)
	}
}

// TestUnitesMaj : relais-maj.path fait appliquer en root la demande
// déposée par l'agent.
func TestUnitesMaj(t *testing.T) {
	chemin := filepath.Join("../../deploy", "systeme/relais-maj.path")
	for nom, attendu := range map[string]string{"PathChanged": "/var/lib/relais/maj/demande", "Unit": "relais-maj.service", "WantedBy": "multi-user.target"} {
		if v := directives(t, chemin, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-maj.path %s = %q, %q attendu", nom, v, attendu)
		}
	}
	service := filepath.Join("../../deploy", "systeme/relais-maj.service")
	for nom, attendu := range map[string]string{"Type": "oneshot", "ExecStart": "/usr/bin/relais-agent maj appliquer",
		"Environment": "RELAIS_AGENT_STATE_DIR=/var/lib/relais", "ConditionPathExists": "/var/lib/relais/maj/demande"} {
		if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-maj.service %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, service, "User"); len(v) != 0 {
		t.Errorf("relais-maj.service hors root : %q", v)
	}
}

// TestUnitesMajConfiance (red team J5, fenêtre du premier passage) :
// relais-maj-confiance.path fait reprendre par root, dès qu'il change,
// confiance.json (première clé, rotations prouvées) dans sa copie des
// clés ; le service tourne en root, sans réseau, n'écrit que la copie.
func TestUnitesMajConfiance(t *testing.T) {
	chemin := filepath.Join("../../deploy", "systeme/relais-maj-confiance.path")
	for nom, attendu := range map[string]string{"PathChanged": "/var/lib/relais/confiance.json", "Unit": "relais-maj-confiance.service", "WantedBy": "multi-user.target"} {
		if v := directives(t, chemin, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-maj-confiance.path %s = %q, %q attendu", nom, v, attendu)
		}
	}
	service := filepath.Join("../../deploy", "systeme/relais-maj-confiance.service")
	for nom, attendu := range map[string]string{"Type": "oneshot", "ExecStart": "/usr/bin/relais-agent maj confiance",
		"Environment": "RELAIS_AGENT_STATE_DIR=/var/lib/relais", "ConditionPathExists": "/var/lib/relais/confiance.json",
		"ReadWritePaths": "/var/lib/relais-maj", "ProtectSystem": "strict", "PrivateNetwork": "yes", "NoNewPrivileges": "yes",
		"CapabilityBoundingSet": "CAP_DAC_READ_SEARCH"} {
		if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-maj-confiance.service %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, service, "User"); len(v) != 0 {
		t.Errorf("relais-maj-confiance.service hors root : %q", v)
	}
}

// TestUnitesPurgeExecutions : relais-executions-purge.timer fait purger
// en root, au démarrage puis toutes les heures, les dossiers d'exécution
// orphelins ; le service n'écrit que dans le dossier des exécutions.
func TestUnitesPurgeExecutions(t *testing.T) {
	timer := filepath.Join("../../deploy", "systeme/relais-executions-purge.timer")
	for nom, attendu := range map[string]string{"OnBootSec": "5min", "OnUnitActiveSec": "1h", "WantedBy": "timers.target"} {
		if v := directives(t, timer, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-executions-purge.timer %s = %q, %q attendu", nom, v, attendu)
		}
	}
	service := filepath.Join("../../deploy", "systeme/relais-executions-purge.service")
	for nom, attendu := range map[string]string{"Type": "oneshot", "ExecStart": "/usr/bin/relais-agent executions purger",
		"ReadWritePaths": "/var/lib/relais-script/executions", "ProtectSystem": "strict", "PrivateNetwork": "yes",
		"NoNewPrivileges": "yes", "CapabilityBoundingSet": "CAP_DAC_OVERRIDE"} {
		if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("relais-executions-purge.service %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, service, "User"); len(v) != 0 {
		t.Errorf("relais-executions-purge.service hors root : %q", v)
	}
	paquet, err := os.ReadFile("../../scripts/paquet.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"relais-executions-purge.timer", "relais-executions-purge.service"} {
		if m := `"$DEPLOY/systeme/` + u + `" "$UNITES/` + u + `" 0644`; !strings.Contains(string(paquet), m) {
			t.Errorf("paquet.sh sans %s", m)
		}
		if !regexp.MustCompile(`deb-systemd-invoke stop [^\n]*\b` + regexp.QuoteMeta(u) + `\b`).MatchString(lireDeploy(t, "debian/prerm")) {
			t.Errorf("prerm : %s non arrêté", u)
		}
	}
	postinst := lireDeploy(t, "debian/postinst")
	if !regexp.MustCompile(`(?m)^UNITES="[^"]*\brelais-executions-purge\.timer\b`).MatchString(postinst) {
		t.Error("postinst : relais-executions-purge.timer hors de UNITES")
	}
	if !strings.Contains(postinst, "deb-systemd-invoke start relais-executions-purge.timer") {
		t.Error("postinst : relais-executions-purge.timer non démarré")
	}
	postrm := lireDeploy(t, "debian/postrm")
	for _, v := range []string{"mask", "purge", "unmask"} {
		if !regexp.MustCompile(`deb-systemd-helper ` + v + ` [^\n]*\brelais-executions-purge\.timer\b`).MatchString(postrm) {
			t.Errorf("postrm : %s sans relais-executions-purge.timer", v)
		}
	}
}

// TestPaquetJalon5 : le paquet embarque les unités, la bibliothèque d'aide
// et python3 ; postinst prépare les dossiers et active relais-maj.path ;
// prerm et postrm le traitent comme relais-systeme.path.
func TestPaquetJalon5(t *testing.T) {
	paquet, err := os.ReadFile("../../scripts/paquet.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{
		`"$DEPLOY/systeme/relais-script@.service" "$UNITES/relais-script@.service" 0644`,
		`"$DEPLOY/systeme/relais-script-reseau@.service" "$UNITES/relais-script-reseau@.service" 0644`,
		`"$DEPLOY/systeme/relais-maj.path" "$UNITES/relais-maj.path" 0644`,
		`"$DEPLOY/systeme/relais-maj.service" "$UNITES/relais-maj.service" 0644`,
		`"$DEPLOY/systeme/relais-maj-confiance.path" "$UNITES/relais-maj-confiance.path" 0644`,
		`"$DEPLOY/systeme/relais-maj-confiance.service" "$UNITES/relais-maj-confiance.service" 0644`,
		`/usr/lib/relais/aide/`,
		// Copie root des clés de confiance (red team J5) : dossier du paquet.
		`install -d -m 0755 "$R/var/lib/relais-maj"`,
	} {
		if !strings.Contains(string(paquet), m) {
			t.Errorf("paquet.sh sans %s", m)
		}
	}
	if !regexp.MustCompile(`(?m)^Depends:.*\bpython3-minimal\b`).MatchString(lireDeploy(t, "debian/control.in")) {
		t.Error("control.in sans python3-minimal")
	}
	postinst := lireDeploy(t, "debian/postinst")
	for _, m := range []string{
		"install -d -o relais -g relais -m 0700 \"$ETAT/maj\"",
		"install -d -o relais -g relais -m 0700 \"$ETAT/executions\"",
		"install -d -o relais -g relais-script -m 0750 /var/lib/relais-script",
		"install -d -o root -g relais-script -m 0750 /var/lib/relais-script/executions",
		"deb-systemd-invoke start relais-maj.path",
		"deb-systemd-invoke start relais-maj-confiance.path",
		// Installation déjà rattachée : la copie root est prise tout de suite.
		"RELAIS_AGENT_STATE_DIR=\"$ETAT\" /usr/bin/relais-agent maj confiance",
		"install -d -o root -g root -m 0755 /var/lib/relais-maj",
		`elif ! deb-systemd-helper debian-installed "$_u"; then`,
	} {
		if !strings.Contains(postinst, m) {
			t.Errorf("postinst sans %s", m)
		}
	}
	for _, u := range []string{"relais-maj.path", "relais-maj-confiance.path"} {
		if !regexp.MustCompile(`(?m)^UNITES="[^"]*\b` + regexp.QuoteMeta(u) + `\b`).MatchString(postinst) {
			t.Errorf("postinst : %s hors de UNITES", u)
		}
	}
	if regexp.MustCompile(`usermod[^\n]*relais-script`).MatchString(postinst) {
		t.Error("postinst : relais-script ajouté à un groupe")
	}
	for _, u := range []string{"relais-maj.path", "relais-maj.service", "relais-maj-confiance.path", "relais-maj-confiance.service"} {
		if !regexp.MustCompile(`deb-systemd-invoke stop [^\n]*\b` + regexp.QuoteMeta(u) + `\b`).MatchString(lireDeploy(t, "debian/prerm")) {
			t.Errorf("prerm : %s non arrêté", u)
		}
	}
	for _, u := range []string{"relais-maj.path", "relais-maj-confiance.path"} {
		if strings.Count(lireDeploy(t, "debian/postrm"), u) < 3 {
			t.Errorf("postrm : %s ni masqué ni purgé", u)
		}
	}
}

// TestCommandeScript : « relais-agent script deposer <zip> » passe par la
// socket locale ; sans archive ou sans socket, il le dit.
func TestCommandeScript(t *testing.T) {
	dir := t.TempDir()
	remplacer(t, &cheminSocket, filepath.Join(dir, "absent.sock"))
	zip := filepath.Join(dir, "perso.zip")
	if err := os.WriteFile(zip, []byte("PK"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args    []string
		attendu string
	}{
		{[]string{"script"}, "script deposer <zip>"},
		{[]string{"script", "lancer", zip}, "script deposer <zip>"},
		{[]string{"script", "deposer", filepath.Join(dir, "absent.zip")}, "absent.zip"},
		{[]string{"script", "deposer", zip}, "absent.sock"},
	} {
		if err := lancer(c.args, &bytes.Buffer{}, dir); err == nil || !strings.Contains(err.Error(), c.attendu) {
			t.Errorf("%v : %v, %q attendu", c.args, err, c.attendu)
		}
	}
	if err := lancer([]string{"danser"}, &bytes.Buffer{}, dir); err == nil || !strings.Contains(err.Error(), "script") {
		t.Errorf("script absent de l'aide : %v", err)
	}
}

// TestIsolementEntreExecutions : toutes les exécutions partagent l'uid
// relais-script ; chacune a son propre espace de PID (PrivatePIDs), sans
// quoi l'une lirait /proc/<pid>/environ d'une autre et les secrets
// d'identifiants qui s'y trouvent. ProtectProc=invisible cache en plus
// les processus des autres comptes. Pas de ProcSubset=pid : nmap lit
// /proc/net. Type=exec, pas forking (incompatible avec PrivatePIDs).
func TestIsolementEntreExecutions(t *testing.T) {
	for _, f := range []string{"systeme/relais-script@.service", "systeme/relais-script-reseau@.service"} {
		service := filepath.Join("../../deploy", f)
		for nom, attendu := range map[string]string{"PrivatePIDs": "yes", "ProtectProc": "invisible", "Type": "exec"} {
			if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
				t.Errorf("%s %s = %q, %q attendu", f, nom, v, attendu)
			}
		}
		if v := directives(t, service, "ProcSubset"); len(v) != 0 {
			t.Errorf("%s ProcSubset %q : /proc/net masqué", f, v)
		}
	}
}

// proprietesService rend les directives [Service] d'une unité du dépôt en
// options « -p clé=valeur » de systemd-run, sans celles qui visent l'état
// d'une exécution réelle (%i, jeton, dossier) ; remplace prend le pas.
func proprietesService(t *testing.T, chemin string, remplace map[string]string) []string {
	t.Helper()
	b, err := os.ReadFile(chemin)
	if err != nil {
		t.Fatal(err)
	}
	ignorees := []string{"ExecStart", "LoadCredential", "StateDirectory", "StateDirectoryMode", "WorkingDirectory", "ReadWritePaths"}
	var p []string
	section := ""
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			section = l
			continue
		}
		k, _, ok := strings.Cut(l, "=")
		if section != "[Service]" || !ok || strings.HasPrefix(l, "#") || slices.Contains(ignorees, k) {
			continue
		}
		if _, ok := remplace[k]; !ok {
			p = append(p, "-p", l)
		}
	}
	for k, v := range remplace {
		p = append(p, "-p", k+"="+v)
	}
	return p
}

// essaiPIDs lance, avec les directives de l'unité (et remplace), une
// exécution A qui garde un secret dans son environnement, puis une
// exécution B qui cherche ce secret dans /proc/*/environ et joint une
// socket du test. Il rend la sortie de B et le pid de B vu par le test
// (SO_PEERCRED), après avoir vérifié que ce pid est résoluble : uid
// relais-script, cgroup de l'unité de B, comme le contrôle de l'agent.
func essaiPIDs(t *testing.T, unite string, remplace map[string]string) (string, int32) {
	t.Helper()
	u, err := user.Lookup("relais-script")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	n := strconv.FormatInt(time.Now().UnixNano(), 36)
	secret := "relais-essai-" + n
	a, b := "relais-essai-pids-a-"+n, "relais-essai-pids-b-"+n
	prop := proprietesService(t, filepath.Join("../../deploy", unite), remplace)

	// Socket abstraite : rien à nettoyer, joignable malgré PrivateTmp et
	// ProtectSystem (même espace réseau).
	ln, err := net.Listen("unix", "@"+b)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	args := append([]string{"--unit=" + a, "--collect", "-p", "Environment=RELAIS_ESSAI_SECRET=" + secret}, prop...)
	if out, err := exec.Command("systemd-run", append(args, "/bin/sleep", "120")...).CombinedOutput(); err != nil {
		t.Fatalf("exécution A : %v\n%s", err, out)
	}
	defer exec.Command("systemctl", "stop", a+".service").Run()

	const client = `import os, socket, sys
vus = fuite = 0
for p in os.listdir('/proc'):
    if p.isdigit():
        vus += 1
        try:
            fuite += sys.argv[2].encode() in open('/proc/%s/environ' % p, 'rb').read()
        except OSError:
            pass
print('PID', os.getpid()); print('VUS', vus); print('FUITE', fuite); sys.stdout.flush()
s = socket.socket(socket.AF_UNIX); s.connect('\0' + sys.argv[1]); s.recv(1)
`
	args = append([]string{"--unit=" + b, "--collect", "--wait", "--pipe"}, prop...)
	cmd := exec.Command("systemd-run", append(args, "/usr/bin/python3", "-c", client, b, secret)...)
	var sortie bytes.Buffer
	cmd.Stdout, cmd.Stderr = &sortie, &sortie
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetDeadline(time.Now().Add(30 * time.Second))
	c, err := ln.Accept()
	if err != nil {
		cmd.Wait()
		t.Fatalf("B ne joint pas la socket : %v\n%s", err, sortie.String())
	}
	var cred *unix.Ucred
	rc, _ := c.(*net.UnixConn).SyscallConn()
	rc.Control(func(fd uintptr) { cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	if err != nil {
		t.Fatal(err)
	}
	cgroup, errC := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", cred.Pid))
	c.Write([]byte{1})
	c.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("exécution B : %v\n%s", err, sortie.String())
	}
	if int(cred.Uid) != uid || cred.Pid <= 1 {
		t.Errorf("SO_PEERCRED : uid %d pid %d", cred.Uid, cred.Pid)
	}
	if errC != nil || !strings.Contains(string(cgroup), "/"+b+".service") {
		t.Errorf("pid %d hors de %s.service : %v\n%s", cred.Pid, b, errC, cgroup)
	}
	return sortie.String(), cred.Pid
}

// TestIsolementPIDReel (Pi, root, systemd 257, RELAIS_TEST_PI=1) : sous
// les directives des deux gabarits, une exécution ne voit que ses
// processus (elle est PID 1 chez elle) et ne lit pas l'environnement
// d'une autre ; l'agent, lui, résout toujours le pid pair (SO_PEERCRED
// rend le pid de son espace) et son cgroup. Témoin : sans PrivatePIDs, le
// secret fuit, preuve que l'essai mesure quelque chose.
func TestIsolementPIDReel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_PI") == "" {
		t.Skip("recette sur le Pi seulement (RELAIS_TEST_PI=1)")
	}
	if os.Geteuid() != 0 {
		t.Fatal("root requis")
	}
	for _, unite := range []string{"systeme/relais-script@.service", "systeme/relais-script-reseau@.service"} {
		sortie, _ := essaiPIDs(t, unite, nil)
		for _, attendu := range []string{"PID 1\n", "VUS 1\n", "FUITE 0\n"} {
			if !strings.Contains(sortie, attendu) {
				t.Errorf("%s : %q absent :\n%s", unite, attendu, sortie)
			}
		}
	}
	temoin, _ := essaiPIDs(t, "systeme/relais-script@.service", map[string]string{"PrivatePIDs": "no", "ProtectProc": "default"})
	if strings.Contains(temoin, "FUITE 0\n") {
		t.Errorf("témoin sans PrivatePIDs : aucune fuite, l'essai ne mesure rien :\n%s", temoin)
	}
}
