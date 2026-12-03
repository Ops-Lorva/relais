package deuxfa

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

func TestCodeSecoursUnique(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	codes, err := NouveauxCodesSecours(ctx, d, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 {
		t.Fatalf("%d codes", len(codes))
	}
	forme := regexp.MustCompile(`^[2-9A-HJ-NP-Z]{5}-[2-9A-HJ-NP-Z]{5}$`)
	vus := map[string]bool{}
	for _, c := range codes {
		if !forme.MatchString(c) || vus[c] {
			t.Errorf("code %q", c)
		}
		vus[c] = true
	}
	var clair int
	d.DB.QueryRow(`SELECT COUNT(*) FROM codes_secours WHERE code_hash LIKE ? OR code_hash = ?`, "%"+codes[0][:5]+"%", codes[0]).Scan(&clair)
	if clair != 0 {
		t.Fatal("code en clair en base")
	}
	if ok, err := UtiliserCodeSecours(ctx, d, u.ID, codes[0]); err != nil || !ok {
		t.Fatalf("premier usage : %v %v", ok, err)
	}
	if ok, _ := UtiliserCodeSecours(ctx, d, u.ID, codes[0]); ok {
		t.Fatal("code réutilisé")
	}
	autre := utilisateur(t, d, "Marc")
	if ok, _ := UtiliserCodeSecours(ctx, d, autre.ID, codes[1]); ok {
		t.Fatal("code d'un autre utilisateur accepté")
	}
	f, err := Lister(ctx, d, u.ID)
	if err != nil || f.SecoursRestants != 9 {
		t.Fatalf("restants : %d %v", f.SecoursRestants, err)
	}
}

func TestRegenererRemplace(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	anciens, err := NouveauxCodesSecours(ctx, d, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	nouveaux, err := NouveauxCodesSecours(ctx, d, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := UtiliserCodeSecours(ctx, d, u.ID, anciens[0]); ok {
		t.Fatal("ancien code accepté")
	}
	if ok, _ := UtiliserCodeSecours(ctx, d, u.ID, nouveaux[0]); !ok {
		t.Fatal("nouveau code refusé")
	}
	var lignes, remplaces int
	d.DB.QueryRow(`SELECT COUNT(*), COUNT(remplace_le) FROM codes_secours`).Scan(&lignes, &remplaces)
	if lignes != 20 || remplaces != 10 {
		t.Fatalf("%d lignes, %d remplacées", lignes, remplaces)
	}
}

func TestCodeSecoursCasseEtTirets(t *testing.T) {
	d := deps(t)
	u := utilisateur(t, d, "Lea")
	ctx := context.Background()
	codes, err := NouveauxCodesSecours(ctx, d, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	saisie := strings.ToLower(strings.ReplaceAll(codes[3], "-", ""))
	if ok, _ := UtiliserCodeSecours(ctx, d, u.ID, " "+saisie+" "); !ok {
		t.Fatalf("saisie %q refusée", saisie)
	}
	if ok, _ := UtiliserCodeSecours(ctx, d, u.ID, ""); ok {
		t.Fatal("code vide accepté")
	}
}
