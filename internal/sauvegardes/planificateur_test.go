package sauvegardes

import (
	"context"
	"database/sql"
	"io"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/notifications"
)

// TestPlanifieeSigneeSysteme : sans archive, le contrôle sauvegarde tout
// de suite, au nom du système ; il ne recommence qu'à l'échéance de la
// planification (chaque jour à 03:00 par défaut, dans le fuseau du hub :
// Europe/Paris sans réglage, comme /settings et les boîtiers) ;
// « Jamais » arrête tout.
func TestPlanifieeSigneeSysteme(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	p := &planificateur{d: d}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	avant := horloge
	t.Cleanup(func() { horloge = avant })
	a := func(q time.Time) { horloge = func() time.Time { return q } }
	a(t0)
	p.verifier(ctx, t0)
	l, err := Lister(d.Cfg.Sauvegardes)
	if err != nil || len(l) != 1 {
		t.Fatalf("archives : %v, %v", l, err)
	}
	var acteur string
	var acteurID sql.NullInt64
	if err := d.DB.QueryRow(`SELECT acteur, acteur_id FROM journal WHERE action = 'journal.backup_created'`).Scan(&acteur, &acteurID); err != nil {
		t.Fatal(err)
	}
	if acteur != "système" || acteurID.Valid {
		t.Fatalf("signée %q (%v)", acteur, acteurID)
	}

	a(t0.Add(15 * time.Hour))
	p.verifier(ctx, t0.Add(15*time.Hour)) // 02:00 à Paris le lendemain
	if l, _ := Lister(d.Cfg.Sauvegardes); len(l) != 1 {
		t.Fatalf("sauvegarde avant l'échéance : %d archives", len(l))
	}
	a(t0.Add(16 * time.Hour))
	p.verifier(ctx, t0.Add(16*time.Hour)) // 03:00 à Paris
	if l, _ := Lister(d.Cfg.Sauvegardes); len(l) != 2 {
		t.Fatalf("pas de sauvegarde à l'échéance : %d archives", len(l))
	}

	if err := EcrireReglages(ctx, d, nil, Reglages{Planif: Planif{Rythme: RythmeJamais}, Garder: 7}); err != nil {
		t.Fatal(err)
	}
	a(t0.Add(100 * time.Hour))
	p.verifier(ctx, t0.Add(100*time.Hour))
	if l, _ := Lister(d.Cfg.Sauvegardes); len(l) != 2 {
		t.Fatalf("sauvegarde planifiée malgré « Jamais » : %d archives", len(l))
	}
}

// TestRattrapageUnique : un hub arrêté pendant plusieurs échéances
// sauvegarde une seule fois au redémarrage, puis reprend le rythme, dans
// le fuseau réglé.
func TestRattrapageUnique(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	ctx := context.Background()
	loc := paris(t)
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau', 'Europe/Paris', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := EcrireReglages(ctx, d, nil, Reglages{Planif: Planif{Rythme: RythmeJour, Heure: "03:00"}, Garder: 7}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Cfg.Sauvegardes, nomArchive("0.6.1", time.Date(2026, 12, 1, 3, 0, 0, 0, loc))), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	avant := horloge
	t.Cleanup(func() { horloge = avant })
	p := &planificateur{d: d}
	for _, c := range []struct {
		quand    time.Time
		archives int
	}{
		{time.Date(2026, 12, 4, 10, 0, 0, 0, loc), 2}, // trois échéances manquées : une sauvegarde
		{time.Date(2026, 12, 4, 10, 1, 0, 0, loc), 2},
		{time.Date(2026, 12, 5, 2, 59, 0, 0, loc), 2},
		{time.Date(2026, 12, 5, 3, 0, 0, 0, loc), 3},
		{time.Date(2026, 12, 5, 3, 1, 0, 0, loc), 3},
	} {
		horloge = func() time.Time { return c.quand }
		p.verifier(ctx, c.quand)
		if l, _ := Lister(d.Cfg.Sauvegardes); len(l) != c.archives {
			t.Fatalf("%v : %d archives, %d attendues", c.quand, len(l), c.archives)
		}
	}
}

// fauxSMTP reçoit des mails en clair et rend leurs destinataires et
// contenus sur recu.
type mailRecu struct{ a, donnees string }

func fauxSMTP(t *testing.T) (hote string, port int, recu chan mailRecu) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	recu = make(chan mailRecu, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				tp := textproto.NewConn(c)
				tp.PrintfLine("220 faux.example.test ESMTP")
				var m mailRecu
				for {
					ligne, err := tp.ReadLine()
					if err != nil {
						return
					}
					verbe, reste, _ := strings.Cut(ligne, " ")
					switch strings.ToUpper(verbe) {
					case "RCPT":
						m.a = strings.Trim(strings.TrimPrefix(reste, "TO:"), "<> ")
						tp.PrintfLine("250 ok")
					case "DATA":
						tp.PrintfLine("354 go")
						b, _ := io.ReadAll(tp.DotReader())
						m.donnees = string(b)
						tp.PrintfLine("250 ok")
						recu <- m
					case "QUIT":
						tp.PrintfLine("221 bye")
						return
					default:
						tp.PrintfLine("250 ok")
					}
				}
			}()
		}
	}()
	a := l.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port, recu
}

// TestEchecNotifie : une sauvegarde planifiée en échec envoie un mail aux
// admins, par la file des notifications ; l'échec n'est pas retenté à
// chaque minute.
func TestEchecNotifie(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	hote, port, recu := fauxSMTP(t)
	admin := &app.Utilisateur{ID: 1, Nom: "Léa", Role: "admin"}
	if err := notifications.EcrireSMTP(ctx, d, admin, notifications.ConfigSMTP{Hote: hote, Port: port, Securite: "aucune", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	notifications.Demarrer(ctx, d)

	// Le dossier de sauvegarde est un fichier : la sauvegarde échoue.
	d.Cfg.Sauvegardes = filepath.Join(t.TempDir(), "fichier")
	if err := os.WriteFile(d.Cfg.Sauvegardes, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := &planificateur{d: d}
	p.verifier(ctx, time.Now())
	select {
	case m := <-recu:
		if m.a != "lea@example.test" || !strings.Contains(m.donnees, "sauvegarde") {
			t.Fatalf("mail %+v", m)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("aucun mail reçu")
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_failed'`).Scan(&n)
	p.verifier(ctx, time.Now().Add(time.Minute))
	var m int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_failed'`).Scan(&m)
	if n != 1 || m != 1 {
		t.Fatalf("échecs journalisés : %d puis %d, 1 attendu", n, m)
	}
	p.verifier(ctx, time.Now().Add(2*time.Hour))
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_failed'`).Scan(&m)
	if m != 2 {
		t.Fatalf("pas de nouvel essai après une heure : %d échecs", m)
	}
}

// TestRetention : 8 archives, garder 7 : la plus ancienne seule est
// retirée ; les fichiers inconnus et les archives incomplètes restent.
func TestRetention(t *testing.T) {
	dossier := t.TempDir()
	debut := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	var noms []string
	for i := range 8 {
		// Versions mêlées : l'ordre vient de la date, pas du nom.
		version := []string{"0.2.0", "0.10.0"}[i%2]
		noms = append(noms, nomArchive(version, debut.Add(time.Duration(i)*24*time.Hour)))
	}
	autres := []string{"notes.txt", "relais_backup_v0.2.0_pas-une-date.zip", noms[0] + suffixeEchec, ".verrou"}
	for _, n := range append(slices.Clone(noms), autres...) {
		if err := os.WriteFile(filepath.Join(dossier, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	retires, err := retenir(dossier, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(retires, noms[:1]) {
		t.Fatalf("retirées %v, attendu %v", retires, noms[:1])
	}
	for _, n := range append(slices.Clone(noms[1:]), autres...) {
		if _, err := os.Stat(filepath.Join(dossier, n)); err != nil {
			t.Errorf("%s : %v", n, err)
		}
	}
	if r, _ := retenir(dossier, 0); len(r) != 0 {
		t.Fatalf("garder 0 a retiré %v", r)
	}
}

// TestRetentionApresSauvegarde : la rétention suit une sauvegarde réussie
// et chaque archive retirée est journalisée.
func TestRetentionApresSauvegarde(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	ctx := context.Background()
	if err := EcrireReglages(ctx, d, nil, Reglages{Planif: Planif{Rythme: RythmeJour, Heure: "03:00"}, Garder: 2}); err != nil {
		t.Fatal(err)
	}
	debut := time.Now().Add(-72 * time.Hour)
	for i := range 3 {
		os.WriteFile(filepath.Join(d.Cfg.Sauvegardes, nomArchive("0.2.0", debut.Add(time.Duration(i)*time.Hour))), []byte("x"), 0o600)
	}
	a, err := Creer(ctx, d, Systeme)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := Lister(d.Cfg.Sauvegardes)
	if len(l) != 2 || l[0].Nom != a.Nom {
		t.Fatalf("archives gardées %v", l)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.backup_removed' AND acteur = 'système'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d retraits journalisés, 2 attendus", n)
	}
}

// TestListeEtNoms : un nom d'archive se relit ; l'ordre est chronologique
// quelles que soient les versions.
func TestListeEtNoms(t *testing.T) {
	quand := time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC)
	nom := nomArchive("0.2.0-rc_1", quand)
	if nom != "relais_backup_v0.2.0-rc-1_2026.12.03_14.30.00.zip" {
		t.Fatalf("nom %q", nom)
	}
	v, q, ok := lireNom(nom)
	if !ok || v != "0.2.0-rc-1" || !q.Equal(quand) {
		t.Fatalf("lu %q %v %v", v, q, ok)
	}
	for _, faux := range []string{"relais_backup_v.zip", "relais_backup_v0.2.0_2026.12.03.zip", "x.zip", "relais_backup_v0.2.0_2026.12.03_14.30.00.zip.incomplet"} {
		if _, _, ok := lireNom(faux); ok {
			t.Errorf("%q reconnu", faux)
		}
	}
}
