package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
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
		{[]string{"executer"}, "executer <id>"},
		{[]string{"executer", "../etat"}, "identifiant"},
		{[]string{"executer", "x-1", "en-trop"}, "executer <id>"},
		{[]string{"aide"}, "aide"},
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
		"ProtectHome", "PrivateTmp", "RuntimeMaxSec", "KillMode", "KillSignal", "TimeoutStopSec", "UMask", "SupplementaryGroups"} {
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
		`/usr/lib/relais/aide/`,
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
		`elif ! deb-systemd-helper debian-installed "$_u"; then`,
	} {
		if !strings.Contains(postinst, m) {
			t.Errorf("postinst sans %s", m)
		}
	}
	if !regexp.MustCompile(`(?m)^UNITES="[^"]*\brelais-maj\.path\b`).MatchString(postinst) {
		t.Error("postinst : relais-maj.path hors de UNITES")
	}
	if regexp.MustCompile(`usermod[^\n]*relais-script`).MatchString(postinst) {
		t.Error("postinst : relais-script ajouté à un groupe")
	}
	if !strings.Contains(lireDeploy(t, "debian/prerm"), "relais-maj.path") {
		t.Error("prerm : relais-maj.path non arrêté")
	}
	if strings.Count(lireDeploy(t, "debian/postrm"), "relais-maj.path") < 3 {
		t.Error("postrm : relais-maj.path ni masqué ni purgé")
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
