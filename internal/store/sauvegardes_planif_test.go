package store

import (
	"database/sql"
	"testing"
)

// TestMigration750: migration 750 translates sauvegarde_intervalle_h
// (kept as is) into sauvegarde_planif, like planifDepuisIntervalle
// (internal/sauvegardes): divisor of 24 → exact rhythm; multiple of 24 →
// every k days; other value → the closest rhythm that never spaces things
// out more; without a readable value, nothing is written (the default
// means every day at 03:00, like the old 24 h default). Nothing else
// changes.
func TestMigration750(t *testing.T) {
	for valeur, attendu := range map[string]string{
		"0":   `{"rythme":"jamais"}`,
		"1":   `{"rythme":"heure"}`,
		"5":   `{"rythme":"cron","cron":"0 */4 * * *"}`,
		"6":   `{"rythme":"6h","heure":"03:00"}`,
		"8":   `{"rythme":"cron","cron":"0 */8 * * *"}`,
		"12":  `{"rythme":"12h","heure":"03:00"}`,
		"24":  `{"rythme":"jour","heure":"03:00"}`,
		"25":  `{"rythme":"jour","heure":"03:00"}`,
		"36":  `{"rythme":"jour","heure":"03:00"}`,
		"48":  `{"rythme":"cron","cron":"0 3 */2 * *"}`,
		"72":  `{"rythme":"cron","cron":"0 3 */3 * *"}`,
		"168": `{"rythme":"cron","cron":"0 3 */7 * *"}`,
		"7":   `{"rythme":"6h","heure":"03:00"}`,
		"13":  `{"rythme":"12h","heure":"03:00"}`,
		"50":  `{"rythme":"cron","cron":"0 3 */2 * *"}`,
		"x":   "",
		"-3":  "",
	} {
		chemin, _ := chargerBase061(t)
		brute, err := sql.Open("sqlite3", "file:"+chemin)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := brute.Exec(`UPDATE reglages SET valeur = ? WHERE cle = 'sauvegarde_intervalle_h'`, valeur); err != nil {
			t.Fatal(err)
		}
		brute.Close()
		db := ouvrirJusqua(t, chemin, "750_sauvegardes_planif.sql")
		var got string
		err = db.QueryRow(`SELECT CAST(valeur AS TEXT) FROM reglages WHERE cle = 'sauvegarde_planif'`).Scan(&got)
		if err != nil && err != sql.ErrNoRows {
			t.Fatal(err)
		}
		if got != attendu {
			t.Errorf("%s h : %q, %q attendu", valeur, got, attendu)
		}
		var garde string
		db.QueryRow(`SELECT CAST(valeur AS TEXT) FROM reglages WHERE cle = 'sauvegarde_intervalle_h'`).Scan(&garde)
		if garde != valeur {
			t.Errorf("%s h : intervalle devenu %q", valeur, garde)
		}
		if n := compter(t, db, `SELECT COUNT(*) FROM reglages WHERE cle = 'sauvegarde_garder' AND CAST(valeur AS TEXT) = '7'`); n != 1 {
			t.Errorf("%s h : rétention changée", valeur)
		}
	}
	// Without an interval setting: nothing is written.
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	// Rename the key (nothing is deleted): the database no longer has an
	// interval.
	if _, err := brute.Exec(`UPDATE reglages SET cle = 'ancien_intervalle' WHERE cle = 'sauvegarde_intervalle_h'`); err != nil {
		t.Fatal(err)
	}
	brute.Close()
	db := ouvrirJusqua(t, chemin, "750_sauvegardes_planif.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM reglages WHERE cle = 'sauvegarde_planif'`); n != 0 {
		t.Errorf("planification écrite sans intervalle : %d", n)
	}
}
