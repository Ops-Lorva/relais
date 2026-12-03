package notifications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// Clés de la table reglages pour le serveur de mail. Elles sont écrites
// sans toucher à la version des réglages poussés aux boîtiers.
const (
	cleSMTPHote        = "smtp_hote"
	cleSMTPPort        = "smtp_port"
	cleSMTPSecurite    = "smtp_securite"
	cleSMTPIdentifiant = "smtp_identifiant"
	cleSMTPMdp         = "smtp_mdp" // scellée
	cleSMTPExpediteur  = "smtp_expediteur"
)

// Sécurités de connexion SMTP proposées.
var securites = []string{"starttls", "tls", "aucune"}

// ErrConfigSMTP signale une configuration SMTP refusée.
var ErrConfigSMTP = errors.New("notifications: configuration SMTP invalide")

// ConfigSMTP est le serveur de mail du hub. Hote vide : pas de mail.
type ConfigSMTP struct {
	Hote        string
	Port        int
	Securite    string // "starttls" | "tls" | "aucune"
	Identifiant string
	MotDePasse  string
	Expediteur  string
}

// LireSMTP rend la configuration SMTP, mot de passe déchiffré. Rien de
// configuré : Port 587, Securite starttls.
func LireSMTP(ctx context.Context, d *app.Deps) (ConfigSMTP, error) {
	c := ConfigSMTP{Port: 587, Securite: "starttls"}
	rows, err := d.DB.QueryContext(ctx, `SELECT cle, valeur, chiffre FROM reglages WHERE cle IN (?, ?, ?, ?, ?, ?)`,
		cleSMTPHote, cleSMTPPort, cleSMTPSecurite, cleSMTPIdentifiant, cleSMTPMdp, cleSMTPExpediteur)
	if err != nil {
		return ConfigSMTP{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var cle string
		var valeur []byte
		var chiffre bool
		if err := rows.Scan(&cle, &valeur, &chiffre); err != nil {
			return ConfigSMTP{}, err
		}
		if chiffre {
			if valeur, err = d.Cles.Ouvrir(valeur); err != nil {
				return ConfigSMTP{}, fmt.Errorf("notifications: %s : %w", cle, err)
			}
		}
		v := string(valeur)
		switch cle {
		case cleSMTPHote:
			c.Hote = v
		case cleSMTPPort:
			c.Port, _ = strconv.Atoi(v)
		case cleSMTPSecurite:
			c.Securite = v
		case cleSMTPIdentifiant:
			c.Identifiant = v
		case cleSMTPMdp:
			c.MotDePasse = v
		case cleSMTPExpediteur:
			c.Expediteur = v
		}
	}
	return c, rows.Err()
}

// valider contrôle la configuration ; un hôte vide désactive le mail et
// n'exige rien d'autre.
func (c *ConfigSMTP) valider() error {
	c.Hote = strings.TrimSpace(c.Hote)
	c.Identifiant = strings.TrimSpace(c.Identifiant)
	c.Expediteur = strings.TrimSpace(c.Expediteur)
	if c.Hote == "" {
		return nil
	}
	if strings.ContainsAny(c.Hote, " /:@") {
		return fmt.Errorf("%w : hôte %q", ErrConfigSMTP, c.Hote)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("%w : port %d", ErrConfigSMTP, c.Port)
	}
	if !slices.Contains(securites, c.Securite) {
		return fmt.Errorf("%w : sécurité %q", ErrConfigSMTP, c.Securite)
	}
	if a, err := mail.ParseAddress(c.Expediteur); err != nil || a.Address != c.Expediteur {
		return fmt.Errorf("%w : expéditeur %q", ErrConfigSMTP, c.Expediteur)
	}
	return nil
}

// EcrireSMTP enregistre la configuration SMTP (mot de passe scellé ; vide,
// il reste inchangé) et l'inscrit au journal.
func EcrireSMTP(ctx context.Context, d *app.Deps, u *app.Utilisateur, c ConfigSMTP) error {
	if err := c.valider(); err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	valeurs := map[string]string{
		cleSMTPHote: c.Hote, cleSMTPPort: strconv.Itoa(c.Port), cleSMTPSecurite: c.Securite,
		cleSMTPIdentifiant: c.Identifiant, cleSMTPExpediteur: c.Expediteur,
	}
	if c.MotDePasse != "" {
		valeurs[cleSMTPMdp] = c.MotDePasse
	}
	for cle, v := range valeurs {
		var stocke any = v
		chiffre := 0
		if cle == cleSMTPMdp {
			if stocke, err = d.Cles.Sceller([]byte(v)); err != nil {
				return err
			}
			chiffre = 1
		}
		if err := ecrireReglage(ctx, tx, cle, stocke, chiffre); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, "notifications.audit.smtp_updated", c.Hote)
	return nil
}

func ecrireReglage(ctx context.Context, tx *sql.Tx, cle string, valeur any, chiffre int) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, ?)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = excluded.chiffre`,
		cle, valeur, chiffre)
	return err
}

// SMTPConfigure dit si un serveur de mail est configuré.
func SMTPConfigure(ctx context.Context, d *app.Deps) bool {
	c, err := LireSMTP(ctx, d)
	if err != nil {
		log.Printf("notifications: lecture SMTP : %v", err)
		return false
	}
	return c.configure()
}

func (c ConfigSMTP) configure() bool { return c.Hote != "" && c.Expediteur != "" }

// ecrireJournal écrit une action (clé de traduction) au journal ; u nil :
// acteur « système ».
func ecrireJournal(ctx context.Context, d *app.Deps, u *app.Utilisateur, action, detail string) {
	var acteurID *int64
	acteur := "système"
	if u != nil {
		acteurID, acteur = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, action, detail); err != nil {
		log.Printf("notifications: journal : %v", err)
	}
}
