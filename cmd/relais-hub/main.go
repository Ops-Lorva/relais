// Commande relais-hub : le hub Relais.
//
//	relais-hub [serve]   sert le hub (défaut)
//	relais-hub genkey    imprime une clé maîtresse neuve, en base64
//	relais-hub sante     interroge /health en local (HEALTHCHECK)
//	relais-hub version   imprime la version
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/boitiers"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/store"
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
	default:
		fmt.Fprintf(os.Stderr, "commande inconnue %q : serve, genkey, sante ou version\n", commande)
		os.Exit(2)
	}
}

// demarrer ouvre la base avec la clé maîtresse de cfg : le témoin est
// créé sur une base neuve, vérifié sinon (ErrMauvaiseCle si la clé ne
// correspond pas, sans rien écrire). Les sessions de terminal laissées
// ouvertes par un arrêt brutal sont marquées interrompues. Deps.Agents
// reste à brancher.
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
	d := &app.Deps{DB: db, Cles: cles, Cfg: cfg}
	if n, err := sessions.MarquerInterrompues(ctx, d); err != nil {
		db.Close()
		return nil, err
	} else if n > 0 {
		log.Printf("%d session(s) de terminal interrompue(s) par l'arrêt précédent", n)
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

	d, err := demarrer(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.DB.Close()
	p := passerelle.New(d)
	d.Agents = p
	ui.Baie = boitiers.Baie(d)
	if err := auth.PreparerInstallation(ctx, d); err != nil {
		return err
	}

	agents := http.NewServeMux()
	agents.Handle("/agent/v1", p.HandlerAgents())
	serveurs := []*http.Server{
		{Addr: cfg.Ecoute, Handler: web.Nouveau(d, p), ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.EcouteAgents, Handler: agents, ReadHeaderTimeout: 10 * time.Second},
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
