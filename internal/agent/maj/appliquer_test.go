package maj

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/depotapt"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// refuse vérifie qu'Appliquer a refusé la demande : erreur, état
// « erreur », dpkg jamais lancé, aucun nouveau paquet gardé.
func (b *banc) refuse(version string) {
	b.t.Helper()
	if err := Appliquer(b.dossier); err == nil {
		b.t.Fatal("Appliquer accepte un paquet refusé")
	}
	if e := b.etat(); e.Etat != agentproto.MajErreur || e.Version != "0.5.0" || e.Raison == "" {
		b.t.Errorf("état = %+v, erreur en 0.5.0 attendue", e)
	}
	if a := b.appels(); a != nil {
		b.t.Errorf("dpkg lancé : %q", a)
	}
	if b.garde(version) != nil {
		b.t.Errorf("paquet %s gardé", version)
	}
}

func (b *banc) paquetDepose(v string) string {
	return filepath.Join(b.dossier, Dossier, nomPaquet(v, "arm64"))
}

func TestMajAltereeRefuseeParRoot(t *testing.T) {
	t.Run("octet modifié après la vérification de l'agent", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		altere := bytes.Clone(c)
		altere[0] ^= 1
		if err := os.WriteFile(b.paquetDepose("0.5.1"), altere, 0o600); err != nil {
			t.Fatal(err)
		}
		b.refuse("0.5.1")
	})
	t.Run("demande réécrite pour le paquet altéré", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		c := contenuPaquet("0.5.1")
		m := b.maj(9, "0.5.1", c)
		b.deposer(m, c)
		altere := append(bytes.Clone(c), "porte dérobée\n"...)
		if err := os.WriteFile(b.paquetDepose("0.5.1"), altere, 0o600); err != nil {
			t.Fatal(err)
		}
		m.SHA256, m.Taille = empreinte(altere), int64(len(altere))
		ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m, Lien: true})
		b.refuse("0.5.1")
	})
	t.Run("clé hors de confiance.json", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		_, autre, _ := signature.Generer()
		c := contenuPaquet("0.5.1")
		m := majSignee(autre, 9, "0.5.1", c)
		// L'agent l'aurait refusée : posée à la main, comme le ferait un
		// compte relais compromis.
		if err := os.WriteFile(b.paquetDepose("0.5.1"), c, 0o600); err != nil {
			t.Fatal(err)
		}
		ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m, Lien: true})
		b.refuse("0.5.1")
	})
	t.Run("lien symbolique à la place du paquet", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		ailleurs := filepath.Join(b.racine, "ailleurs.deb")
		if err := os.Rename(b.paquetDepose("0.5.1"), ailleurs); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ailleurs, b.paquetDepose("0.5.1")); err != nil {
			t.Fatal(err)
		}
		b.refuse("0.5.1")
	})
	t.Run("version hors motif", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		c := contenuPaquet("../x")
		m := b.maj(9, "../x", c)
		ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m})
		if err := Appliquer(b.dossier); err == nil {
			t.Fatal("version ../x acceptée")
		}
		if a := b.appels(); a != nil {
			t.Errorf("dpkg lancé : %q", a)
		}
	})
}

func ecrireJSON(t *testing.T, chemin string, v any) {
	t.Helper()
	j, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chemin, j, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSainAttendu(t *testing.T) {
	t.Run("nouvelle version saine", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		if err := Appliquer(b.dossier); err != nil {
			t.Fatal(err)
		}
		if e := b.etat(); e.ID != 9 || e.Etat != agentproto.MajOK || e.Version != "0.5.1" {
			t.Errorf("état = %+v, ok en 0.5.1 attendu", e)
		}
		if a, att := b.appels(), []string{b.appel("0.5.1", c)}; !reflect.DeepEqual(a, att) {
			t.Errorf("dpkg = %q, attendu %q", a, att)
		}
		// La demande traitée n'est pas rejouée : renommée, jamais effacée.
		if _, err := os.Stat(filepath.Join(b.dossier, Dossier, FichierDemande)); !os.IsNotExist(err) {
			t.Errorf("demande encore en place : %v", err)
		}
	})
	retour := func(t *testing.T, b *banc, c, courant []byte) {
		t.Helper()
		if err := Appliquer(b.dossier); err == nil {
			t.Fatal("Appliquer rend nil après un retour")
		}
		if e := b.etat(); e.ID != 9 || e.Etat != agentproto.MajRetour || e.Version != "0.5.0" || e.Raison == "" {
			t.Errorf("état = %+v, retour en 0.5.0 attendu", e)
		}
		if a, att := b.appels(), []string{b.appel("0.5.1", c), b.appel("0.5.0", courant)}; !reflect.DeepEqual(a, att) {
			t.Errorf("dpkg = %q, attendu %q", a, att)
		}
	}
	t.Run("pas sain dans le délai : version précédente", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := b.aptCourant()
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		retour(t, b, c, courant)
	})
	t.Run("sain ancien ou d'une autre version : ne compte pas", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := b.aptCourant()
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		// Écrit par l'ancienne version, puis une heure plus tôt.
		ecrireJSON(t, b.sain, sain{Version: "0.5.0", Heure: time.Now().Unix() + 5})
		retour(t, b, c, courant)
		b2 := nouveauBanc(t)
		courant = b2.aptCourant()
		b2.deposer(b2.maj(9, "0.5.1", c), c)
		ecrireJSON(t, b2.sain, sain{Version: "0.5.1", Heure: time.Now().Add(-time.Hour).Unix()})
		retour(t, b2, c, courant)
	})
	t.Run("dpkg en échec : version précédente", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := b.aptCourant()
		t.Setenv("FAUX_DPKG_ECHEC", "0.5.1")
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		retour(t, b, c, courant)
	})
	t.Run("retour impossible : erreur", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		t.Setenv("FAUX_DPKG_ECHEC", "0.5.*")
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		if err := Appliquer(b.dossier); err == nil {
			t.Fatal("Appliquer rend nil")
		}
		if e := b.etat(); e.Etat != agentproto.MajErreur {
			t.Errorf("état = %+v, erreur attendue", e)
		}
	})
}

// depot sert le dépôt APT f en local et le donne à l'aide root ; pool
// remplace, s'il est donné, le contenu servi du paquet 0.5.0 arm64.
func depot(t *testing.T, f *depotapt.Faux, pool []byte) {
	t.Helper()
	fichiers := f.Fichiers()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chemin := strings.TrimPrefix(r.URL.Path, "/apt/")
		b, ok := fichiers[chemin]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if pool != nil && strings.HasSuffix(chemin, nomPaquet("0.5.0", "arm64")) {
			b = pool
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	remplacer(t, &urlDepot, srv.URL+"/apt")
	remplacer(t, &clesDepot, f.Cle())
}

// fauxDepot rend un dépôt signé qui publie contenu comme 0.5.0 arm64.
func fauxDepot(t *testing.T, contenu []byte) *depotapt.Faux {
	f := depotapt.NouveauFaux(t)
	f.Ajouter("relais-agent", "0.5.0", "arm64", contenu)
	return f
}

func TestPaquetsGardes(t *testing.T) {
	t.Run("depuis le cache APT, puis gardés à chaque passage", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := b.aptCourant()
		c1 := contenuPaquet("0.5.1")
		t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
		b.deposer(b.maj(9, "0.5.1", c1), c1)
		if err := Appliquer(b.dossier); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b.garde("0.5.0"), courant) || !bytes.Equal(b.garde("0.5.1"), c1) {
			t.Fatal("0.5.0 (cache APT) et 0.5.1 pas gardés")
		}
		// Passage suivant : 0.5.1 tourne, absente du cache APT.
		remplacer(t, &versionCourante, "0.5.1")
		c2 := contenuPaquet("0.5.2")
		t.Setenv("FAUX_DPKG_SAIN_VERSION", "")
		b.deposer(b.maj(10, "0.5.2", c2), c2)
		Appliquer(b.dossier)
		if e := b.etat(); e.Etat != agentproto.MajRetour || e.Version != "0.5.1" {
			t.Fatalf("état = %+v, retour en 0.5.1 attendu", e)
		}
		// Rien n'est effacé, rien n'est réécrit, y compris la version
		// refusée.
		for v, att := range map[string][]byte{"0.5.0": courant, "0.5.1": c1, "0.5.2": c2} {
			if !bytes.Equal(b.garde(v), att) {
				t.Errorf("paquet gardé %s = %q, attendu %q", v, b.garde(v), att)
			}
		}
		if a := b.appels(); a[len(a)-1] != b.appel("0.5.1", c1) {
			t.Errorf("retour par %q, attendu %q", a[len(a)-1], b.appel("0.5.1", c1))
		}
	})
	t.Run("depuis le dépôt APT signé", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := contenuPaquet("0.5.0 depot")
		depot(t, fauxDepot(t, courant), nil)
		t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		if err := Appliquer(b.dossier); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b.garde("0.5.0"), courant) {
			t.Errorf("0.5.0 gardé = %q", b.garde("0.5.0"))
		}
	})
	t.Run("clé du dépôt donnée par RELAIS_AGENT_APT_KEY_FILE", func(t *testing.T) {
		b := nouveauBanc(t)
		courant := contenuPaquet("0.5.0 depot")
		f := fauxDepot(t, courant)
		depot(t, f, nil)
		cle := filepath.Join(b.racine, "depot.asc")
		os.WriteFile(cle, f.Cle(), 0o644)
		remplacer(t, &clesDepot, depotapt.CleOfficielle)
		t.Setenv("RELAIS_AGENT_APT_KEY_FILE", cle)
		t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		if err := Appliquer(b.dossier); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("paquet du dépôt altéré : rien d'installé", func(t *testing.T) {
		b := nouveauBanc(t)
		depot(t, fauxDepot(t, contenuPaquet("0.5.0 depot")), contenuPaquet("0.5.0 piégé"))
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		b.refuse("0.5.0")
	})
	t.Run("index signé par une autre clé : rien d'installé", func(t *testing.T) {
		b := nouveauBanc(t)
		depot(t, fauxDepot(t, contenuPaquet("0.5.0 depot")), nil)
		remplacer(t, &clesDepot, depotapt.NouveauFaux(t).Cle())
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		b.refuse("0.5.0")
	})
	t.Run("clé officielle par défaut : dépôt d'une autre clé refusé", func(t *testing.T) {
		b := nouveauBanc(t)
		depot(t, fauxDepot(t, contenuPaquet("0.5.0 depot")), nil)
		remplacer(t, &clesDepot, depotapt.CleOfficielle)
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		b.refuse("0.5.0")
	})
	t.Run("paquet courant introuvable : rien d'installé", func(t *testing.T) {
		b := nouveauBanc(t)
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		b.refuse("0.5.0")
	})
	t.Run("lien posé à la place de paquets/ : refusé", func(t *testing.T) {
		b := nouveauBanc(t)
		b.aptCourant()
		ailleurs := filepath.Join(b.racine, "ailleurs")
		os.Mkdir(ailleurs, 0o755)
		if err := os.Symlink(ailleurs, b.paquets()); err != nil {
			t.Fatal(err)
		}
		c := contenuPaquet("0.5.1")
		b.deposer(b.maj(9, "0.5.1", c), c)
		if err := Appliquer(b.dossier); err == nil {
			t.Fatal("paquets/ en lien accepté")
		}
		if a := b.appels(); a != nil {
			t.Errorf("dpkg lancé : %q", a)
		}
	})
}

// TestRelaisNeDevientPasRoot (red team J5, critique) : un compte relais
// compromis réécrit confiance.json avec sa clé, signe un paquet piégé et
// dépose la demande ; root vérifie avec sa copie des clés et refuse.
func TestRelaisNeDevientPasRoot(t *testing.T) {
	b := nouveauBanc(t)
	b.aptCourant()
	pub, priv, _ := signature.Generer() // clé de l'attaquant, jamais vue du hub
	b.ecrireConfiance(pub)
	c := []byte("paquet piégé : postinst = id > /root/pwn\n")
	m := majSignee(priv, 42, "9.9.9", c)
	if err := os.WriteFile(b.paquetDepose("9.9.9"), c, 0o600); err != nil {
		t.Fatal(err)
	}
	ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m})
	b.refuse("9.9.9")
}

// TestPremierPassageDeRoot : copie root vide, la clé de confiance.json est
// prise au premier passage, puis le paquet signé par elle s'installe.
func TestPremierPassageDeRoot(t *testing.T) {
	b := nouveauBanc(t)
	b.aptCourant()
	vide := filepath.Join(b.racine, "racine-vide")
	remplacer(t, &racineConfiance, vide)
	t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
	c := contenuPaquet("0.5.1")
	b.deposer(b.maj(9, "0.5.1", c), c)
	if err := Appliquer(b.dossier); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(vide, "confiance.json")); err != nil {
		t.Errorf("copie root non écrite : %v", err)
	}
}

// TestAccepterParRoot : une clé acceptée côté agent n'installe rien ;
// « sudo relais-agent maj accepter <empreinte> » la fait entrer dans la
// copie root, puis le paquet signé par elle s'installe.
func TestAccepterParRoot(t *testing.T) {
	b := nouveauBanc(t)
	b.aptCourant()
	pub, priv, _ := signature.Generer()
	b.ecrireConfiance(pub)
	c := contenuPaquet("0.5.1")
	m := majSignee(priv, 9, "0.5.1", c)
	if err := os.WriteFile(b.paquetDepose("0.5.1"), c, 0o600); err != nil {
		t.Fatal(err)
	}
	ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m})
	b.refuse("0.5.1")

	if _, err := Accepter(b.dossier, scripts.Empreinte(base64.StdEncoding.EncodeToString(pub)), "tech"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAUX_DPKG_SAIN_VERSION", "0.5.1")
	ecrireJSON(t, filepath.Join(b.dossier, Dossier, FichierDemande), demande{MajAgent: m})
	if err := Appliquer(b.dossier); err != nil {
		t.Fatal(err)
	}
}

// TestAccepterEmpreinteInconnue : une empreinte qui ne correspond à
// aucune clé reçue du hub est refusée avec un message propre à la mise à
// jour, pas celui des scripts.
func TestAccepterEmpreinteInconnue(t *testing.T) {
	b := nouveauBanc(t)
	pub, _, _ := signature.Generer()
	b.ecrireConfiance(pub)
	autre, _, _ := signature.Generer()
	_, err := Accepter(b.dossier, scripts.Empreinte(base64.StdEncoding.EncodeToString(autre)), "tech")
	if !errors.Is(err, ErrEmpreinteInconnue) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "aucune mise à jour en attente avec cette empreinte") || strings.Contains(err.Error(), "script") {
		t.Fatalf("message %q", err)
	}
}

// TestRetrogradationRefusee (red team J5) : root n'installe pas une
// version inférieure ou égale à celle qui tourne, même signée ; un hub
// compromis ne ramène pas le parc à une version vulnérable. Le retour
// automatique (TestSainAttendu) passe, lui, par root seul.
func TestRetrogradationRefusee(t *testing.T) {
	for _, v := range []string{"0.4.9", "0.5.0", "0.5.0~rc.1", "0.1.12"} {
		t.Run(v, func(t *testing.T) {
			b := nouveauBanc(t)
			b.aptCourant()
			c := contenuPaquet(v)
			b.deposer(b.maj(9, v, c), c)
			b.refuse(v)
			if e := b.etat(); !strings.Contains(e.Raison, v) {
				t.Errorf("raison %q sans la version refusée", e.Raison)
			}
		})
	}
}

func TestComparerVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		att  int
	}{
		{"0.5.0", "0.5.0", 0},
		{"0.4.9", "0.5.0", -1},
		{"0.10.0", "0.9.9", 1},
		{"0.5.0~rc.1", "0.5.0", -1},
		{"0.5.0~rc.1", "0.5.0~rc.2", -1},
		{"0.5.0+1", "0.5.0", 1},
		{"0.5.1~rc.1", "0.5.0+2", 1},
		{"1.0.0", "0.99.99", 1},
	} {
		if r := comparerVersions(c.a, c.b); r != c.att {
			t.Errorf("comparerVersions(%q, %q) = %d, %d attendu", c.a, c.b, r, c.att)
		}
		if r := comparerVersions(c.b, c.a); r != -c.att {
			t.Errorf("comparerVersions(%q, %q) = %d, %d attendu", c.b, c.a, r, -c.att)
		}
	}
}

// TestConfianceDesLaPremiereCle (red team J5, fenêtre du premier passage) :
// « relais-agent maj confiance », lancé en root par
// relais-maj-confiance.path dès que confiance.json change, prend la
// première clé tant que la copie root est vide ; ensuite, seule une
// rotation prouvée entre, comme pour « maj appliquer ».
func TestConfianceDesLaPremiereCle(t *testing.T) {
	b := nouveauBanc(t)
	vide := filepath.Join(b.racine, "racine-vide")
	remplacer(t, &racineConfiance, vide)
	if err := Confiance(b.dossier); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(vide, "confiance.json")); err != nil {
		t.Fatalf("première clé non prise par root : %v", err)
	}
	c := contenuPaquet("0.5.1")
	m := b.maj(9, "0.5.1", c)
	verifiePar := func(priv ed25519.PrivateKey) error {
		s := sha256.Sum256(c)
		return scripts.VerifierSignature(vide, signature.ID(priv.Public().(ed25519.PublicKey)),
			signature.ChargeAgent(m.Version, m.Arch, s[:]), signature.Signer(priv, signature.ChargeAgent(m.Version, m.Arch, s[:])))
	}
	if err := verifiePar(b.priv); err != nil {
		t.Fatalf("clé du hub absente de la copie root : %v", err)
	}
	// Un compte relais compromis réécrit ensuite confiance.json : rien
	// n'entre sans rotation signée.
	pub, priv, _ := signature.Generer()
	b.ecrireConfiance(pub)
	if err := Confiance(b.dossier); err != nil {
		t.Fatal(err)
	}
	if verifiePar(priv) == nil {
		t.Fatal("clé de l'attaquant prise par root")
	}
}
