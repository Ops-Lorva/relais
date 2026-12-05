package store

import (
	"database/sql"
	"testing"
)

// TestMigration750 : la migration 750 traduit sauvegarde_intervalle_h
// (gardé tel quel) en sauvegarde_planif ; 24 → chaque jour à 03:00,
// 12 et 6 → à partir de 03:00, 1 → toutes les heures, 0 → jamais,
// k jours → cron « 0 3 */k * * », autre valeur → cron « 0 */N * * * » ;
// sans valeur lisible, rien n'est écrit (le défaut vaut chaque jour à
// 03:00, comme l'ancien défaut de 24 h). Rien d'autre ne change.
func TestMigration750(t *testing.T) {
	for valeur, attendu := range map[string]string{
		"0":  `{"rythme":"jamais"}`,
		"1":  `{"rythme":"heure"}`,
		"6":  `{"rythme":"6h","heure":"03:00"}`,
		"12": `{"rythme":"12h","heure":"03:00"}`,
		"24": `{"rythme":"jour","heure":"03:00"}`,
		"48": `{"rythme":"cron","cron":"0 3 */2 * *"}`,
		"8":  `{"rythme":"cron","cron":"0 */8 * * *"}`,
		"5":  `{"rythme":"cron","cron":"0 */5 * * *"}`,
		"x":  "",
		"-3": "",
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
	// Sans réglage d'intervalle : rien n'est écrit.
	chemin, _ := chargerBase061(t)
	brute, err := sql.Open("sqlite3", "file:"+chemin)
	if err != nil {
		t.Fatal(err)
	}
	// Renommer la clé (rien n'est supprimé) : la base n'a plus d'intervalle.
	if _, err := brute.Exec(`UPDATE reglages SET cle = 'ancien_intervalle' WHERE cle = 'sauvegarde_intervalle_h'`); err != nil {
		t.Fatal(err)
	}
	brute.Close()
	db := ouvrirJusqua(t, chemin, "750_sauvegardes_planif.sql")
	if n := compter(t, db, `SELECT COUNT(*) FROM reglages WHERE cle = 'sauvegarde_planif'`); n != 0 {
		t.Errorf("planification écrite sans intervalle : %d", n)
	}
}
