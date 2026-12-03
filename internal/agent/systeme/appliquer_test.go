package systeme

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAppliquer(t *testing.T) {
	racine := nouvelleRacine(t)
	x := &fauxExecuteur{}
	dossier := deposerDemande(t, demandeType())
	avant := time.Now().Unix()
	r, err := Appliquer(dossier, x, racine)
	if err != nil || !r.OK || r.Version != 3 || r.Erreur != "" || r.Quand < avant {
		t.Fatalf("%+v %v", r, err)
	}
	b, _ := os.ReadFile(filepath.Join(racine, "etc/relais/parefeu.nft"))
	if string(b) != reglesParefeu(valider_(t, demandeType())) {
		t.Fatalf("parefeu.nft : %q", b)
	}
	if !x.a("nft -f " + filepath.Join(racine, "etc/relais/parefeu.nft")) {
		t.Fatalf("%v", x.lances())
	}
	if info, err := os.Stat(filepath.Join(dossier, FichierResultat)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("resultat.json : %v %v", info, err)
	}
	if relu, _, _ := LireResultat(dossier); relu != r {
		t.Fatalf("relu %+v", relu)
	}
}

// TestParefeuRefuse : nft refuse les règles, l'erreur est remontée et le
// reste n'est pas appliqué.
func TestParefeuRefuse(t *testing.T) {
	x := &fauxExecuteur{echouer: map[string]error{"nft": errors.New("syntax error")}}
	r, err := Appliquer(deposerDemande(t, demandeType()), x, nouvelleRacine(t))
	if err != nil || r.OK || !strings.Contains(r.Erreur, "syntax error") {
		t.Fatalf("%+v %v", r, err)
	}
	if x.a("systemctl") {
		t.Fatalf("suite appliquée : %v", x.lances())
	}
}

// TestParefeuVerifieAvantDEcrire : nft -c valide un fichier temporaire
// avant que parefeu.nft ne soit remplacé ; un fichier refusé ne remplace
// jamais la dernière demande acceptée, que relais-parefeu rejoue.
func TestParefeuVerifieAvantDEcrire(t *testing.T) {
	racine := nouvelleRacine(t)
	chemin := filepath.Join(racine, "etc/relais/parefeu.nft")
	acceptee := demandeType()
	if r, _ := Appliquer(deposerDemande(t, acceptee), &fauxExecuteur{}, racine); !r.OK {
		t.Fatalf("%+v", r)
	}
	voulu := reglesParefeu(valider_(t, acceptee))

	refusee := demandeType()
	refusee.Version = 4
	refusee.WebReseauClient = "non"
	x := &fauxExecuteur{echouer: map[string]error{"nft -c": errors.New("syntax error")}}
	r, err := Appliquer(deposerDemande(t, refusee), x, racine)
	if err != nil || r.OK || !strings.Contains(r.Erreur, "syntax error") {
		t.Fatalf("%+v %v", r, err)
	}
	if b, _ := os.ReadFile(chemin); string(b) != voulu {
		t.Fatalf("parefeu.nft remplacé par une demande refusée : %q", b)
	}
	if x.a("nft -f ") {
		t.Fatalf("règles refusées chargées : %v", x.lances())
	}
	if l := x.lances(); len(l) == 0 || strings.HasSuffix(l[0], chemin) {
		t.Fatalf("vérification sur parefeu.nft lui-même : %v", l)
	}

	// Demande acceptée : vérifiée sur le temporaire, puis chargée depuis
	// parefeu.nft, renommé entre les deux.
	refusee.Version = 5
	x = &fauxExecuteur{}
	if r, _ := Appliquer(deposerDemande(t, refusee), x, racine); !r.OK {
		t.Fatalf("%+v", r)
	}
	l := x.lances()
	if len(l) < 2 || !strings.HasPrefix(l[0], "nft -c -f ") || strings.HasSuffix(l[0], chemin) || l[1] != "nft -f "+chemin {
		t.Fatalf("commandes : %v", l)
	}
	if b, _ := os.ReadFile(chemin); string(b) != reglesParefeu(valider_(t, refusee)) {
		t.Fatalf("parefeu.nft : %q", b)
	}
	if _, err := os.Stat(strings.TrimPrefix(l[0], "nft -c -f ")); !os.IsNotExist(err) {
		t.Fatalf("temporaire resté en place : %v", err)
	}
}

// TestIdempotent : la même demande une deuxième fois ne réécrit rien et ne
// relance que le pare-feu (perdu au redémarrage, il est toujours rechargé).
func TestIdempotent(t *testing.T) {
	racine := nouvelleRacine(t)
	d := demandeType()
	d.SSHMotDePasse = true
	Appliquer(deposerDemande(t, d), &fauxExecuteur{}, racine)
	avant := fichiers(t, racine)
	infos := map[string]time.Time{}
	for k := range avant {
		i, _ := os.Lstat(filepath.Join(racine, k))
		infos[k] = i.ModTime()
	}
	time.Sleep(10 * time.Millisecond)
	x := &fauxExecuteur{}
	r, _ := Appliquer(deposerDemande(t, d), x, racine)
	if !r.OK {
		t.Fatalf("%+v", r)
	}
	if apres := fichiers(t, racine); !reflect.DeepEqual(apres, avant) {
		t.Fatalf("fichiers changés :\n%v\n%v", avant, apres)
	}
	for k, m := range infos {
		if i, _ := os.Lstat(filepath.Join(racine, k)); !i.ModTime().Equal(m) {
			t.Errorf("%s réécrit", k)
		}
	}
	if l := x.lances(); len(l) != 1 || !strings.HasPrefix(l[0], "nft -f ") {
		t.Fatalf("commandes : %v", l)
	}
	for k := range avant {
		if strings.HasSuffix(k, ".avant-relais") {
			t.Errorf("%s : rien n'existait avant Relais", k)
		}
	}
}

// TestAppliquerReel applique une demande au vrai système (root, sur le
// boîtier) : RELAIS_TEST_SYSTEME=1.
func TestAppliquerReel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_SYSTEME") != "1" {
		t.Skip("RELAIS_TEST_SYSTEME=1 pour toucher au vrai système")
	}
	if os.Geteuid() != 0 {
		t.Fatal("root attendu")
	}
	d := demandeType()
	d.NTP = nil
	d.Fuseau = "Europe/Paris"
	r, err := Appliquer(deposerDemande(t, d), ExecuteurSysteme{}, "/")
	if err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	sortie, err := exec.Command("nft", "list", "table", "inet", "relais").CombinedOutput()
	if err != nil || !strings.Contains(string(sortie), "policy drop") {
		t.Fatalf("%s %v", sortie, err)
	}
}
