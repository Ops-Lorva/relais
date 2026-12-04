package agentproto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestScriptsAllerRetour(t *testing.T) {
	sp := ScriptPublie{Slug: "diagnostic", Version: "1.2.0", SHA256: "ab12", Signature: "c2ln", CleID: "0123456789abcdef", Public: "client", Taille: 4096}
	s := Scripts{Version: 4, Liste: []ScriptPublie{sp}}
	var rs Scripts
	contient(t, allerRetour(t, TScripts, s, &rs), `"version":4`, `"slug":"diagnostic"`, `"version":"1.2.0"`,
		`"sha256":"ab12"`, `"signature":"c2ln"`, `"cle_id":"0123456789abcdef"`, `"public":"client"`, `"taille":4096`)
	if !reflect.DeepEqual(rs, s) {
		t.Fatalf("relu %+v", rs)
	}
	var rok ScriptsOK
	contient(t, allerRetour(t, TScriptsOK, ScriptsOK{Version: 4, Refuses: []string{"diagnostic@1.2.0"}}, &rok), `"version":4`, `"refuses":["diagnostic@1.2.0"]`)
	b, _ := json.Marshal(ScriptsOK{Version: 4})
	if strings.Contains(string(b), "refuses") {
		t.Fatalf("refuses sérialisé vide : %s", b)
	}
}

func TestExecutionAllerRetour(t *testing.T) {
	l := ExecutionLancer{ID: "x-1", Script: ScriptPublie{Slug: "recuperer-config", Version: "1.0.0"},
		Params: map[string]string{"enregistrer": "true"}, Secrets: map[string]string{VariableIdentifiant("acces", ChampPass): "s3cret"},
		Connexion: "console:console1", Destination: "site", UtilisateurID: 7, Origine: OrigineHub}
	var rl ExecutionLancer
	contient(t, allerRetour(t, TExecutionLancer, l, &rl), `"id":"x-1"`, `"script":{"slug":"recuperer-config"`,
		`"params":{"enregistrer":"true"}`, `"secrets":{"RELAIS_ACCES_PASS":"s3cret"}`, `"connexion":"console:console1"`,
		`"destination":"site"`, `"utilisateur_id":7`, `"origine":"hub"`, `"local":false`)
	if !reflect.DeepEqual(rl, l) {
		t.Fatalf("relu %+v", rl)
	}
	var ra ExecutionAnnuler
	contient(t, allerRetour(t, TExecutionAnnuler, ExecutionAnnuler{ID: "x-1"}, &ra), `"id":"x-1"`)

	var re ExecutionEtat
	contient(t, allerRetour(t, TExecutionEtat, ExecutionEtat{ID: "x-1", Etape: 2, Statut: StatutOK, Message: "config lue"}, &re),
		`"id":"x-1"`, `"etape":2`, `"statut":"ok"`, `"message":"config lue"`)
	var rso ExecutionSortie
	contient(t, allerRetour(t, TExecutionSortie, ExecutionSortie{ID: "x-1", Lignes: []string{"Switch#", "●●●●"}}, &rso), `"lignes":["Switch#","●●●●"]`)
	f := ExecutionFin{ID: "x-1", Code: CodeAnnulee, DerniereErreur: "annulée", Debut: 1796227200, Fin: 1796227260}
	var rf ExecutionFin
	contient(t, allerRetour(t, TExecutionFin, f, &rf), `"code":-1`, `"derniere_erreur":"annulée"`, `"debut":1796227200`, `"fin":1796227260`)
	if rf != f {
		t.Fatalf("relu %+v", rf)
	}

	loc := ExecutionLocale{ID: "l-3", Slug: "diagnostic", Version: "1.0.0", Local: true, UtilisateurID: 4, Technicien: "lea",
		Origine: OrigineWeb, Params: map[string]string{"port": "console1"}, Connexion: "console:console1", Destination: "dossier:12",
		Etapes: []ExecutionEtat{{ID: "l-3", Etape: 1, Statut: StatutOK}}, Lignes: []string{"ok"}, Debut: 1, Fin: 2, Code: 0}
	var rloc ExecutionLocale
	contient(t, allerRetour(t, TExecutionLocale, loc, &rloc), `"technicien":"lea"`, `"origine":"web"`, `"destination":"dossier:12"`, `"local":true`)
	if !reflect.DeepEqual(rloc, loc) {
		t.Fatalf("relu %+v", rloc)
	}
}

func TestConfianceEtMajAllerRetour(t *testing.T) {
	c := ClePublication{ID: "0123456789abcdef", Publique: "cHVi", SignatureRotation: "c2ln", SigneePar: "fedcba9876543210"}
	var rc ClePublication
	contient(t, allerRetour(t, TClePublication, c, &rc), `"id":"0123456789abcdef"`, `"publique":"cHVi"`, `"signature_rotation":"c2ln"`, `"signee_par":"fedcba9876543210"`)
	if rc != c {
		t.Fatalf("relu %+v", rc)
	}
	var rce ConfianceEtat
	contient(t, allerRetour(t, TConfianceEtat, ConfianceEtat{Cles: []string{"0123456789abcdef"}, Refusee: "aaaaaaaaaaaaaaaa"}, &rce),
		`"cles":["0123456789abcdef"]`, `"refusee":"aaaaaaaaaaaaaaaa"`)

	m := MajAgent{ID: 9, Version: "0.5.1", Arch: "arm64", SHA256: "ab", Signature: "c2ln", CleID: "0123456789abcdef", Taille: 9000000}
	var rm MajAgent
	contient(t, allerRetour(t, TMajAgent, m, &rm), `"id":9`, `"version":"0.5.1"`, `"arch":"arm64"`, `"taille":9000000`)
	if rm != m {
		t.Fatalf("relu %+v", rm)
	}
	var rme MajEtat
	contient(t, allerRetour(t, TMajEtat, MajEtat{ID: 9, Etat: MajRetour, Version: "0.5.0", Raison: "pas sain en 120 s"}, &rme),
		`"etat":"retour"`, `"version":"0.5.0"`, `"raison":"pas sain en 120 s"`)

	var rli Lister
	contient(t, allerRetour(t, TListerValeurs, Lister{ID: "v-1", Script: "vlan-trunk", Version: "1.0.0", Champ: "vlan"}, &rli),
		`"script":"vlan-trunk"`, `"champ":"vlan"`)
	var rl Liste
	contient(t, allerRetour(t, TListe, Liste{ID: "v-1", Valeurs: []json.RawMessage{json.RawMessage(`{"valeur":"10"}`)}}, &rl),
		`"valeurs":[{"valeur":"10"}]`)
}

func TestDestination(t *testing.T) {
	for s, id := range map[string]int64{"": 0, DestinationSite: 0, DestinationBibliotheque: 0, "dossier:12": 12} {
		got, err := LireDestination(s)
		if err != nil || got != id {
			t.Errorf("LireDestination(%q) = %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"dossier:", "dossier:0", "dossier:-3", "dossier:12a", "Site", "../x", "bibliotheque:3"} {
		if _, err := LireDestination(s); err == nil {
			t.Errorf("LireDestination(%q) accepté", s)
		}
	}
	if EnteteExecution != "X-Relais-Execution" || EnteteNom != "X-Relais-Nom" || EnteteDestination != "X-Relais-Destination" || TailleMaxDepot != 64<<20 {
		t.Fatal("constantes du dépôt des fichiers d'exécution")
	}
}

func TestIDExecution(t *testing.T) {
	for _, id := range []string{"x-1", "l-0123456789abcdef", "a"} {
		if !IDExecutionValide(id) {
			t.Errorf("%q refusé", id)
		}
	}
	for _, id := range []string{"", "X-1", "-a", "a/b", "a b", "a.service", strings.Repeat("a", 64)} {
		if IDExecutionValide(id) {
			t.Errorf("%q accepté", id)
		}
	}
}

func TestVariables(t *testing.T) {
	if v := VariableParam("ip_boitier"); v != "RELAIS_PARAM_IP_BOITIER" {
		t.Errorf("VariableParam %q", v)
	}
	for champ, v := range map[string]string{ChampUser: "RELAIS_ACCES_USER", ChampPass: "RELAIS_ACCES_PASS", ChampEnable: "RELAIS_ACCES_ENABLE",
		ChampCleSSH: "RELAIS_ACCES_CLE_SSH", ChampSNMP: "RELAIS_ACCES_SNMP"} {
		if got := VariableIdentifiant("acces", champ); got != v {
			t.Errorf("VariableIdentifiant(acces, %s) = %q", champ, got)
		}
	}
}

func TestAgentSansScripts(t *testing.T) {
	for v, ancien := range map[string]bool{
		"0.4.0": true, "0.4.9-3-gabc": true, "0.3.1": true,
		"0.5.0": false, "0.5.0-rc.1": false, "0.6.0": false, "dev": false, "": false,
	} {
		if got := AgentSansScripts(v); got != ancien {
			t.Errorf("AgentSansScripts(%q) = %v, attendu %v", v, got, ancien)
		}
	}
	if AgentTropAncien("0.4.0") {
		t.Error("la garde du jalon 4 a bougé")
	}
}
