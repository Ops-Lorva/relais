// Command relais-hub: the Relais hub.
//
//	relais-hub [serve]                 serves the hub (default)
//	relais-hub genkey                  prints a fresh master key, in base64
//	relais-hub sante                   queries /health locally (HEALTHCHECK)
//	relais-hub version                 prints the version
//	relais-hub reset-2fa <email>       removes two-factor authentication from an account
//	relais-hub check-library <folder>  checks a folder of scripts and configurations
//	relais-hub backup                  backs up the hub (hub running or not)
//	relais-hub backups                 lists the backup archives
//	relais-hub restore <archive> [--force] [--password-file <f>]
//	                                   restores an archive, hub stopped
//	relais-hub rotate-key              re-seals the data under a new master key, hub
//	                                   stopped (RELAIS_NEW_MASTER_KEY or RELAIS_NEW_MASTER_KEY_FILE)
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
	"sort"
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
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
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
	case "rotate-key":
		cfg, err := app.ChargerConfig(os.Getenv)
		if err != nil {
			log.Fatal(err)
		}
		os.Exit(rotateKeyCLI(context.Background(), cfg, os.Args[2:], os.Getenv, os.Stdout))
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
		fmt.Fprintf(os.Stderr, "commande inconnue %q : serve, genkey, sante, version, reset-2fa, check-library, backup, backups, restore ou rotate-key\n", commande)
		os.Exit(2)
	}
}

// argument returns os.Args[i], empty if it is missing.
func argument(i int) string {
	if len(os.Args) > i {
		return os.Args[i]
	}
	return ""
}

// reinitialiserDeuxFA removes the factors of the account with address email.
// The hub may be running: its terminal sessions are not touched.
// Returns the exit code: 0 done, 1 error, 2 usage.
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

// verifierBibliotheque lists the errors of the sources folder. Returns the
// exit code: 0 valid, 1 errors, 2 usage.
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

// sauvegarderCLI creates an archive, applies retention and prints its
// name. The hub may be running: the database is copied hot, and neither
// the sessions nor anything else is touched. Returns the exit code.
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

// listerSauvegardes prints the archives, most recent first.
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

// restaurerCLI reads restore <archive> [--force] [--password-file <f>] and
// restores, hub stopped. An archive given by its bare name is looked up
// in the backup folder. Returns 0 done, 1 refusal or error, 2 usage.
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

// rotateKeyCLI re-seals the data folder of cfg under the new master key,
// read from RELAIS_NEW_MASTER_KEY or RELAIS_NEW_MASTER_KEY_FILE (env), never
// from the arguments, which ps would show. Hub stopped. Returns 0 done, 1
// refusal or error, 2 usage.
func rotateKeyCLI(ctx context.Context, cfg app.Config, args []string, env func(string) string, sortie io.Writer) int {
	const usage = "usage : RELAIS_NEW_MASTER_KEY_FILE=<fichier> relais-hub rotate-key (ou RELAIS_NEW_MASTER_KEY), hub arrêté"
	if len(args) > 0 {
		fmt.Fprintln(sortie, usage)
		return 2
	}
	valeur, fichier := env("RELAIS_NEW_MASTER_KEY"), env("RELAIS_NEW_MASTER_KEY_FILE")
	if valeur == "" && fichier == "" {
		fmt.Fprintln(sortie, usage)
		return 2
	}
	nouvelle, _, err := chiffrement.ChargerCle(valeur, fichier)
	if err != nil {
		fmt.Fprintf(sortie, "nouvelle clé maîtresse : %v\n", err)
		return 1
	}
	r, err := sauvegardes.RotateMasterKey(ctx, cfg, nouvelle, []string{fichier}, time.Now())
	clear(nouvelle)
	if err != nil {
		fmt.Fprintf(sortie, "rotation refusée : %v\n", err)
		return 1
	}
	if r.Resumed {
		fmt.Fprintln(sortie, "rotation interrompue terminée")
	} else {
		noms := make([]string, 0, len(r.Values))
		for k := range r.Values {
			noms = append(noms, k)
		}
		sort.Strings(noms)
		for _, k := range noms {
			fmt.Fprintf(sortie, "%s\t%d valeur(s)\n", k, r.Values[k])
		}
		fmt.Fprintf(sortie, "clés de publication\t%d\nfichiers rescellés\t%d\nfichiers en clair copiés\t%d\n", r.PublishingKeys, r.Files, r.Copied)
		for _, l := range r.Unreadable {
			fmt.Fprintf(sortie, "déjà illisible avant la rotation, repris tel quel : %s\n", l)
		}
		for _, l := range r.OtherKey {
			fmt.Fprintf(sortie, "scellé par une autre clé, repris tel quel : %s\n", l)
		}
		for _, l := range r.Skipped {
			fmt.Fprintf(sortie, "ni fichier ni dossier, non repris : %s\n", l)
		}
	}
	fmt.Fprintf(sortie, "état précédent (ancienne clé) déplacé dans %s\n", r.PreviousState)
	fmt.Fprintln(sortie, "remplacer maintenant RELAIS_MASTER_KEY ou RELAIS_MASTER_KEY_FILE par la nouvelle clé, puis démarrer le hub")
	return 0
}

// ouvrirBase opens the database with the master key of cfg, without
// changing anything in the state of the hub that may be running (see demarrer).
func ouvrirBase(ctx context.Context, cfg app.Config) (*app.Deps, error) {
	// Neither a backup nor anything else on a half-restored or half-rotated
	// data folder.
	if err := sauvegardes.CheckRestore(cfg.Donnees); err != nil {
		return nil, err
	}
	if err := sauvegardes.CheckRotation(cfg.Donnees); err != nil {
		return nil, err
	}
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

// demarrer opens the database with the master key of cfg: the witness is
// created on a fresh database, checked otherwise (ErrMauvaiseCle if the key
// does not match, without writing anything). Terminal sessions left open
// by an abrupt stop are marked interrupted. Deps.Agents and Deps.Tunnel
// remain to be wired. A restore that did not finish makes it refuse, before
// anything is created: the hub would otherwise start as a fresh install.
func demarrer(ctx context.Context, cfg app.Config) (*app.Deps, error) {
	if err := sauvegardes.CheckRestore(cfg.Donnees); err != nil {
		return nil, err
	}
	if err := sauvegardes.CheckRotation(cfg.Donnees); err != nil {
		return nil, err
	}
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
	// 0.6 configurations converted into site files (0.7 redesign), before
	// the service. A failure does not prevent startup: whatever is left is
	// converted at the next startup, without duplicates.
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
	if cfg.AuditStdout {
		journal.CopierVers(os.Stdout)
	}
	avertirProxy(cfg, log.Writer())
	ctx, arreter := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer arreter()

	// The lock on the data folder makes a restore (or a second hub) refuse
	// to run while this hub is running.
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
	docsite.StartSurveys(ctx, d)
	profils.Demarrer(ctx, d)
	clesssh.Demarrer(ctx, d)
	acces.Demarrer(ctx, d)
	majagent.Demarrer(ctx, d)
	operations.Demarrer(ctx, d)
	deuxfa.Demarrer(ctx, d)
	auth.Demarrer(ctx, d)
	d.Evenements.Surveiller(ctx)
	if err := bastion.Demarrer(ctx, d); err != nil {
		return fmt.Errorf("rebond SSH (RELAIS_SSH_LISTEN=%s) : %w", cfg.SSHListen, err)
	}

	serveurs := serveursHTTP(cfg, web.Nouveau(d, p), p.HandlerAgents())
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

// avertirProxy writes to w one line of warning when the public address is
// in https, so behind a TLS proxy, and no proxy is trusted: every client
// then has the proxy's address, in the limits and in the journal.
func avertirProxy(cfg app.Config, w io.Writer) {
	if strings.HasPrefix(cfg.URLPublique, "https://") && len(cfg.ProxiesFiables) == 0 {
		log.New(w, "", log.LstdFlags).Print("warning: RELAIS_PUBLIC_URL is https but RELAIS_TRUSTED_PROXIES is empty: " +
			"rate limits and journalled addresses will be those of the proxy")
	}
}

// sante queries /health on the local web port; 0 if the hub answers ok.
// serveursHTTP returns the servers of the web port and of the agents'
// port. IdleTimeout closes the idle keep-alive connections; no
// ReadTimeout nor WriteTimeout: they would also bound the WebSockets
// (terminal, web screen, agents) and the large uploads and downloads.
func serveursHTTP(cfg app.Config, site, agents http.Handler) []*http.Server {
	return []*http.Server{
		{Addr: cfg.Ecoute, Handler: site, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute},
		{Addr: cfg.EcouteAgents, Handler: agents, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute},
	}
}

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
