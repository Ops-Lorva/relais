package lignes

import (
	"maps"
	"strconv"
	"strings"
	"testing"
)

func TestAnalyserGuillemets(t *testing.T) {
	cas := []struct {
		nom, ligne string
		attendu    Ligne
	}{
		{"simple", `@vlan id=10 nom=Voix`, Ligne{Type: "vlan", Champs: map[string]string{"id": "10", "nom": "Voix"}}},
		{"guillemets", `@interface nom=Gi1/0/1 etat=up description="Bureau 12, prise B"`,
			Ligne{Type: "interface", Champs: map[string]string{"nom": "Gi1/0/1", "etat": "up", "description": "Bureau 12, prise B"}}},
		{"échappement", `@alerte niveau=critique message="il a dit \"non\" puis \\ fin"`,
			Ligne{Type: "alerte", Champs: map[string]string{"niveau": "critique", "message": `il a dit "non" puis \ fin`}}},
		{"valeur vide", `@equipement serie=FOC1234X567 nom= version=""`,
			Ligne{Type: "equipement", Champs: map[string]string{"serie": "FOC1234X567", "nom": "", "version": ""}}},
		{"espaces multiples", "@stockage   fs=flash:  total=128000000\tlibre=64000000  ",
			Ligne{Type: "stockage", Champs: map[string]string{"fs": "flash:", "total": "128000000", "libre": "64000000"}}},
		{"sans champ", `@equipement`, Ligne{Type: "equipement", Champs: map[string]string{}}},
		{"clé inconnue écartée", `@vlan id=20 couleur=bleu`, Ligne{Type: "vlan", Champs: map[string]string{"id": "20"}}},
		{"fichier", `@fichier fs=flash: nom=c2960-lanbasek9-mz.152-7.E9.bin taille=26476544 etat=en_service`,
			Ligne{Type: "fichier", Champs: map[string]string{"fs": "flash:", "nom": "c2960-lanbasek9-mz.152-7.E9.bin", "taille": "26476544", "etat": "en_service"}}},
		{"voisin", `@voisin nom=sw-etage2 modele="cisco WS-C2960X-48FPD-L" adresse=192.0.2.12 port_local=Gi1/0/48 port_distant=Gi1/0/1 protocole=cdp`,
			Ligne{Type: "voisin", Champs: map[string]string{"nom": "sw-etage2", "modele": "cisco WS-C2960X-48FPD-L", "adresse": "192.0.2.12",
				"port_local": "Gi1/0/48", "port_distant": "Gi1/0/1", "protocole": "cdp"}}},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			l, ok := Analyser(c.ligne)
			if !ok {
				t.Fatalf("Analyser(%q) refusée", c.ligne)
			}
			if l.Type != c.attendu.Type || !maps.Equal(l.Champs, c.attendu.Champs) {
				t.Fatalf("Analyser(%q) = %+v, %+v attendu", c.ligne, l, c.attendu)
			}
		})
	}

	refusees := []string{
		``,
		`equipement serie=X`,           // pas de @
		`@etape 1 ok`,                  // ligne d'étape, pas une donnée
		`@inconnu a=b`,                 // type inconnu
		`@vlan id=10 nom="Voix`,        // guillemet non fermé
		`@vlan id=10 nom="Voix"x`,      // texte collé après le guillemet
		`@vlan id=10 nom="a\q"`,        // échappement inconnu
		`@vlan id`,                     // clé sans valeur
		`@vlan =10`,                    // valeur sans clé
		`@vlan id=10 id=11`,            // clé en double
		`@vlan ID=10`,                  // clé en majuscules
		`@vlan id=dix`,                 // id non numérique
		`@vlan id=5000`,                // hors 1–4094
		`@stockage fs=flash: total=-1`, // taille négative
		`@stockage fs=flash: libre=beaucoup`,
		`@fichier nom=a.bin etat=supprime`, // état hors liste
		`@equipement mode=autre`,           // mode hors liste
		"@vlan id=10 nom=\"a\x00b\"",       // caractère de contrôle
		"@vlan id=10 nom=\xff\xfe",         // UTF-8 invalide
		"@vlanid=10",                       // type collé
	}
	for _, s := range refusees {
		if l, ok := Analyser(s); ok {
			t.Errorf("Analyser(%q) = %+v acceptée", s, l)
		}
	}
}

// TestLignesHostiles : valeurs énormes, champs innombrables, HTML. Les
// bornes tiennent ; le HTML reste un texte, échappé par qui l'affiche.
func TestLignesHostiles(t *testing.T) {
	// Valeur de plus de 1 Kio : refusée.
	if _, ok := Analyser(`@interface nom=Gi1/0/1 description=` + strings.Repeat("a", TailleValeurMax+1)); ok {
		t.Error("valeur de plus de 1 Kio acceptée")
	}
	if l, ok := Analyser(`@interface nom=Gi1/0/1 description=` + strings.Repeat("a", TailleValeurMax)); !ok || len(l.Champs["description"]) != TailleValeurMax {
		t.Error("valeur de 1 Kio refusée")
	}
	// Plus de 32 champs : refusée, même en clés inconnues.
	var b strings.Builder
	b.WriteString("@interface nom=Gi1/0/1")
	for i := range ChampsMax {
		b.WriteString(" c" + strconv.Itoa(i) + "=1")
	}
	if _, ok := Analyser(b.String()); ok {
		t.Error("plus de 32 champs acceptés")
	}
	// Ligne démesurée : refusée sans être lue en entier.
	if _, ok := Analyser("@interface nom=" + strings.Repeat("x", 10<<20)); ok {
		t.Error("ligne de 10 Mio acceptée")
	}
	// HTML : gardé tel quel (texte), jamais interprété ici.
	html := `<script>alert(1)</script><img src=x onerror=alert(2)>`
	l, ok := Analyser(`@interface nom=Gi1/0/2 description="` + strings.ReplaceAll(html, `"`, `\"`) + `"`)
	if !ok || l.Champs["description"] != html {
		t.Fatalf("description %q, %q attendue", l.Champs["description"], html)
	}
	// Une ligne lisible qui commence par @ sans être une donnée n'est pas
	// prise pour une donnée.
	if EstDonnee("@ 10:00 sauvegarde finie") || EstDonnee("@etape 2 ok") || !EstDonnee("@vlan id=1") || !EstDonnee("@vlan id=dix") {
		t.Error("EstDonnee")
	}
}

// TestTypes : la liste des types reconnus est celle de la décision 1.
func TestTypes(t *testing.T) {
	for _, ty := range []string{TypeEquipement, TypeInterface, TypeVLAN, TypeVoisin, TypeStockage, TypeFichier, TypeAlerte} {
		if !EstDonnee("@" + ty) {
			t.Errorf("type %s non reconnu", ty)
		}
	}
}
