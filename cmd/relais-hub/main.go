// Commande relais-hub : le hub Relais.
//
//	relais-hub [serve]                 sert le hub (défaut)
//	relais-hub genkey                  imprime une clé maîtresse neuve, en base64
//	relais-hub sante                   interroge /health en local (HEALTHCHECK)
//	relais-hub version                 imprime la version
//	relais-hub reset-2fa <email>       retire la double authentification d'un compte
//	relais-hub check-library <dossier> vérifie un dossier de scripts et de configurations
//	relais-hub backup                  sauvegarde le hub (hub en marche ou non)
//	relais-hub backups                 liste les archives de sauvegarde
//	relais-hub restore <archive> [--force] [--password-file <f>]
//	                                   restaure une archive, hub arrêté
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/boitiers"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/clesssh"
	"github.com/Ops-Lorva/relais/internal/configs"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/majagent"
	"github.com/Ops-Lorva/relais/internal/modeles"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/operations"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/sources"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/web"
)

func main() {
	commande := "serve"
	if len(os.Args) > 1 {
		commande = os.Args[1]
	}
	switch commande {
	case "serve":
		if err := servir(); err != nil {
			log.Fatal(err)
		}
	case "genkey":
		cle := make([]byte, chiffrement.TailleCle)
		if _, err := rand.Read(cle); err != nil {
			log.Fatal(err)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(cle))
	case "sante":
		os.Exit(sante())
	case "version":
		fmt.Println("relais-hub", app.Version)
	case "reset-2fa":
		cfg, err := app.ChargerConfig(os.Getenv)
		if err != nil {
			log.Fatal(err)
		}
		os.Exit(reinitialiserDeuxFA(context.Background(), cfg, argument(2), os.Stderr))
	case "check-library":
		os.Exit(verifierBibliotheque(argument(2), os.Stderr))
	case "backup", "backups", "restore":
		cfg, err := app.ChargerConfig(os.Getenv)
		if err != nil {
			log.Fatal(err)
		}
		switch commande {
		case "backup":
			os.Exit(sauvegarderCLI(context.Background(), cfg, os.Stdout))
		case "backups":
			os.Exit(listerSauvegardes(cfg, os.Stdout))
		default:
			os.Exit(restaurerCLI(context.Background(), cfg, os.Args[2:], os.Stdout))
		}
	default:
		fmt.Fprintf(os.Stderr, "commande inconnue %q : serve, genkey, sante, version, reset-2fa, check-library, backup, backups ou restore\n", commande)
		os.Exit(2)
	}
}

// argument rend os.Args[i], vide s'il manque.
func argument(i int) string {
	if len(os.Args) > i {
		return os.Args[i]
	}
	return ""
}

// reinitialiserDeuxFA retire les facteurs du compte d'adresse email. Le
// hub peut tourner : ses sessions de terminal ne sont pas touchées.
// Rend le code de sortie : 0 fait, 1 erreur, 2 usage.
func reinitialiserDeuxFA(ctx context.Context, cfg app.Config, email string, sortie io.Writer) int {
	if email == "" {
		fmt.Fprintln(sortie, "usage : relais-hub reset-2fa <email>")
		return 2
	}
	d, err := ouvrirBase(ctx, cfg)
	if err != nil {
		fmt.Fprintln(sortie, err)
		return 1
	}
	defer d.DB.Close()
	if err := auth.ReinitialiserDeuxFA(ctx, d, email, "console"); err != nil {
		fmt.Fprintf(sortie, "%s : %v\n", email, err)
		return 1
	}
	fmt.Fprintf(sortie, "%s : double authentification réinitialisée\n", email)
	return 0
}

// verifierBibliotheque liste les erreurs du dossier de sources. Rend le
// code de sortie : 0 valide, 1 erreurs, 2 usage.
func verifierBibliotheque(dossier string, sortie io.Writer) int {
	if dossier == "" {
		fmt.Fprintln(sortie, "usage : relais-hub check-library <dossier>")
		return 2
	}
	if info, err := os.Stat(dossier); err != nil || !info.IsDir() {
		fmt.Fprintf(sortie, "%s : dossier introuvable\n", dossier)
		return 1
	}
	errs := sources.VerifierDossier(dossier)
	for _, err := range errs {
		fmt.Fprintln(sortie, err)
	}
	if len(errs) > 0 {
		return 1
	}
	return 0
}

// sauvegarderCLI crée une archive, applique la rétention et imprime son
// nom. Le hub peut tourner : la base est copiée à chaud, et ni les
// sessions ni rien d'autre n'est touché. Rend le code de sortie.
func sauvegarderCLI(ctx context.Context, cfg app.Config, sortie io.Writer) int {
	d, err := ouvrirBase(ctx, cfg)
	if err != nil {
		fmt.Fprintln(sortie, err)
		return 1
	}
	defer d.DB.Close()
	a, err := sauvegardes.Creer(ctx, d, sauvegardes.LigneDeCommande)
	if err != nil {
		fmt.Fprintf(sortie, "sauvegarde : %v\n", err)
		return 1
	}
	fmt.Fprintln(sortie, a.Nom)
	return 0
}

// listerSauvegardes imprime les archives, la plus récente d'abord.
func listerSauvegardes(cfg app.Config, sortie io.Writer) int {
	l, err := sauvegardes.Lister(cfg.Sauvegardes)
	if err != nil {
		fmt.Fprintln(sortie, err)
		return 1
	}
	for _, a := range l {
		fmt.Fprintf(sortie, "%s\t%d\t%s\t%s\n", a.Nom, a.Taille, a.CreeLe.Format(time.RFC3339), a.VersionHub)
	}
	return 0
}

// restaurerCLI lit restore <archive> [--force] [--password-file <f>] et
// restaure, hub arrêté. Une archive donnée par son seul nom est cherchée
// dans le dossier de sauvegarde. Rend 0 fait, 1 refus ou erreur, 2 usage.
func restaurerCLI(ctx context.Context, cfg app.Config, args []string, sortie io.Writer) int {
	const usage = "usage : relais-hub restore <archive> [--force] [--password-file <fichier>]"
	var archive, fichierMdp string
	forcer := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--force" || a == "-force":
			forcer = true
		case a == "--password-file" || a == "-password-file":
			if i+1 == len(args) {
				fmt.Fprintln(sortie, usage)
				return 2
			}
			i++
			fichierMdp = args[i]
		case strings.HasPrefix(a, "-") || archive != "":
			fmt.Fprintln(sortie, usage)
			return 2
		default:
			archive = a
		}
	}
	if archive == "" {
		fmt.Fprintln(sortie, usage)
		return 2
	}
	if _, err := os.Stat(archive); err != nil && filepath.Base(archive) == archive {
		archive = filepath.Join(cfg.Sauvegardes, archive)
	}
	mdp := ""
	if fichierMdp != "" {
		b, err := os.ReadFile(fichierMdp)
		if err != nil {
			fmt.Fprintln(sortie, err)
			return 1
		}
		mdp = strings.TrimRight(string(b), "\r\n")
	}
	r, err := sauvegardes.Restaurer(ctx, cfg, archive, mdp, forcer, time.Now())
	if err != nil {
		fmt.Fprintf(sortie, "restauration refusée : %v\n", err)
		return 1
	}
	fmt.Fprintf(sortie, "%s restaurée (hub %s, %s) : %d fichier(s)\n", r.Archive, r.VersionHub, r.CreeLe, r.Fichiers)
	if r.AncienEtat != "" {
		fmt.Fprintf(sortie, "état précédent déplacé dans %s\n", r.AncienEtat)
	}
	return 0
}

// ouvrirBase ouvre la base avec la clé maîtresse de cfg, sans rien
// changer à l'état du hub qui tourne peut-être (voir demarrer).
func ouvrirBase(ctx context.Context, cfg app.Config) (*app.Deps, error) {
	cles, err := chiffrement.NouveauTrousseau(cfg.Cle)
	if err != nil {
		return nil, err
	}
	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, "relais.db"))
	if err != nil {
		return nil, err
	}
	if err := verifierTemoin(ctx, db, cles); err != nil {
		db.Close()
		return nil, err
	}
	return &app.Deps{DB: db, Cles: cles, Cfg: cfg, Evenements: evenements.NouveauBus()}, nil
}

// demarrer ouvre la base avec la clé maîtresse de cfg : le témoin est
// créé sur une base neuve, vérifié sinon (ErrMauvaiseCle si la clé ne
// correspond pas, sans rien écrire). Les sessions de terminal laissées
// ouvertes par un arrêt brutal sont marquées interrompues. Deps.Agents et
// Deps.Tunnel restent à brancher.
func demarrer(ctx context.Context, cfg app.Config) (*app.Deps, error) {
	cles, err := chiffrement.NouveauTrousseau(cfg.Cle)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Donnees, 0o700); err != nil {
		return nil, err
	}
	db, err := store.Ouvrir(ctx, filepath.Join(cfg.Donnees, "relais.db"))
	if err != nil {
		return nil, err
	}
	if err := verifierTemoin(ctx, db, cles); err != nil {
		db.Close()
		return nil, err
	}
	d := &app.Deps{DB: db, Cles: cles, Cfg: cfg, Evenements: evenements.NouveauBus()}
	if n, err := sessions.MarquerInterrompues(ctx, d); err != nil {
		db.Close()
		return nil, err
	} else if n > 0 {
		log.Printf("%d session(s) de terminal interrompue(s) par l'arrêt précédent", n)
	}
	// Configurations de la 0.6 converties en fichiers des sites (refonte
	// 0.7), avant le service. Un échec n'empêche pas de démarrer : ce qui
	// reste se convertit au démarrage suivant, sans doublon.
	if err := configs.Convertir(ctx, d); err != nil {
		log.Printf("conversion des configurations interrompue, reprise au prochain démarrage : %v", err)
	}
	return d, nil
}

func verifierTemoin(ctx context.Context, db *sql.DB, cles *chiffrement.Trousseau) error {
	var temoin []byte
	err := db.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin)
	if errors.Is(err, sql.ErrNoRows) {
		if temoin, err = cles.Temoin(); err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, `INSERT INTO meta (cle, valeur) VALUES ('temoin', ?)`, temoin)
		return err
	}
	if err != nil {
		return err
	}
	if err := cles.VerifierTemoin(temoin); err != nil {
		return fmt.Errorf("la clé maîtresse ne correspond pas à cette base : %w", err)
	}
	return nil
}

func servir() error {
	cfg, err := app.ChargerConfig(os.Getenv)
	if err != nil {
		return err
	}
	ctx, arreter := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer arreter()

	// Le verrou du dossier de données fait refuser une restauration (ou un
	// second hub) tant que ce hub tourne.
	liberer, err := sauvegardes.VerrouillerHub(cfg.Donnees)
	if err != nil {
		return err
	}
	defer liberer()
	d, err := demarrer(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.DB.Close()
	p := passerelle.New(d)
	d.Agents = p
	tun, err := tunnel.New(d)
	if err != nil {
		return err
	}
	d.Tunnel = tun
	ui.CompterBoitiers = boitiers.Compteur(d)
	if err := auth.PreparerInstallation(ctx, d); err != nil {
		return err
	}
	if err := tun.Demarrer(ctx, p.HandlerAgents()); err != nil {
		return fmt.Errorf("tunnel : %w", err)
	}
	notifications.Demarrer(ctx, d)
	techniciens.Demarrer(ctx, d)
	sources.Demarrer(ctx, d)
	modeles.Demarrer(ctx, d)
	sauvegardes.Demarrer(ctx, d)
	profils.Demarrer(ctx, d)
	clesssh.Demarrer(ctx, d)
	acces.Demarrer(ctx, d)
	majagent.Demarrer(ctx, d)
	operations.Demarrer(ctx, d)
	deuxfa.Demarrer(ctx, d)
	if err := bastion.Demarrer(ctx, d); err != nil {
		return fmt.Errorf("rebond SSH (RELAIS_SSH_LISTEN=%s) : %w", cfg.SSHListen, err)
	}

	serveurs := []*http.Server{
		{Addr: cfg.Ecoute, Handler: web.Nouveau(d, p), ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.EcouteAgents, Handler: p.HandlerAgents(), ReadHeaderTimeout: 10 * time.Second},
	}
	erreurs := make(chan error, len(serveurs))
	for _, s := range serveurs {
		go func() {
			if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				erreurs <- fmt.Errorf("écoute %s : %w", s.Addr, err)
			}
		}()
	}
	log.Printf("relais-hub %s : web %s, agents %s, clé maîtresse (%s)", app.Version, cfg.Ecoute, cfg.EcouteAgents, cfg.SourceCle)

	select {
	case err = <-erreurs:
	case <-ctx.Done():
		log.Print("arrêt demandé")
	}
	fin, annuler := context.WithTimeout(context.Background(), 10*time.Second)
	defer annuler()
	for _, s := range serveurs {
		s.Shutdown(fin)
	}
	return err
}

// sante interroge /health sur le port web local ; 0 si le hub répond ok.
func sante() int {
	port := "8470"
	if v := os.Getenv("RELAIS_LISTEN"); v != "" {
		if _, p, err := net.SplitHostPort(v); err == nil {
			port = p
		}
	}
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, res.Status)
		return 1
	}
	return 0
}
