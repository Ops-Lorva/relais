package notifications

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// delaiTestWebhook borne l'envoi direct d'un webhook de test.
const delaiTestWebhook = 10 * time.Second

// typesWebhook sont les sortes de cibles prises en charge.
var typesWebhook = []string{"discord", "slack", "json"}

// clientWebhooks envoie les webhooks ; remplacé par les tests pour faire
// confiance à un certificat de test.
var clientWebhooks = &http.Client{}

var (
	// ErrWebhook signale une cible refusée (nom, type, langue, événements).
	ErrWebhook = errors.New("notifications: webhook invalide")
	// ErrURLWebhook signale une URL refusée : https exigé, http admis pour
	// une cible json sur une adresse privée seulement.
	ErrURLWebhook = errors.New("notifications: URL de webhook refusée")
	// ErrWebhookInconnu : aucune cible de cet identifiant.
	ErrWebhookInconnu = errors.New("notifications: webhook inconnu")
)

// Webhook est une cible de webhook, sans son URL ni son secret, qui ne
// sont jamais relus en clair hors de l'envoi.
type Webhook struct {
	ID         int64
	Nom        string
	Type       string // "discord" | "slack" | "json"
	Langue     string
	Evenements []evenements.Type
	Actif      bool
}

func (w *Webhook) valider() error {
	w.Nom = strings.TrimSpace(w.Nom)
	switch {
	case w.Nom == "" || len(w.Nom) > 100:
		return fmt.Errorf("%w : nom", ErrWebhook)
	case !slices.Contains(typesWebhook, w.Type):
		return fmt.Errorf("%w : type %q", ErrWebhook, w.Type)
	case !slices.Contains(i18n.Langues, w.Langue):
		return fmt.Errorf("%w : langue %q", ErrWebhook, w.Langue)
	}
	for _, t := range w.Evenements {
		if _, ok := evenements.Definir(t); !ok {
			return fmt.Errorf("%w : événement %q", ErrWebhook, t)
		}
	}
	return nil
}

// validerURL accepte une URL https, ou http vers une adresse IP privée
// pour une cible json.
func validerURL(typ, brute string) error {
	u, err := url.Parse(brute)
	if err != nil || u.Host == "" || u.User != nil {
		return ErrURLWebhook
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		ip, err := netip.ParseAddr(u.Hostname())
		if typ == "json" && err == nil && (ip.IsPrivate() || ip.IsLoopback()) {
			return nil
		}
	}
	return ErrURLWebhook
}

func joindre(ts []evenements.Type) string {
	s := make([]string, len(ts))
	for i, t := range ts {
		s[i] = string(t)
	}
	return strings.Join(s, ",")
}

func separer(s string) []evenements.Type {
	var ts []evenements.Type
	for _, t := range strings.Split(s, ",") {
		if t != "" {
			ts = append(ts, evenements.Type(t))
		}
	}
	return ts
}

// ListerWebhooks rend toutes les cibles, actives d'abord, puis par nom.
func ListerWebhooks(ctx context.Context, d *app.Deps) ([]Webhook, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, type, langue, evenements, actif FROM webhooks ORDER BY actif DESC, nom COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ws []Webhook
	for rows.Next() {
		var w Webhook
		var evts string
		if err := rows.Scan(&w.ID, &w.Nom, &w.Type, &w.Langue, &evts, &w.Actif); err != nil {
			return nil, err
		}
		w.Evenements = separer(evts)
		ws = append(ws, w)
	}
	return ws, rows.Err()
}

// NouveauSecret tire un secret de signature : 32 octets en hexadécimal.
func NouveauSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// AjouterWebhook enregistre une cible, URL et secret scellés, et
// l'inscrit au journal. Pour une cible json sans secret, un secret est
// tiré ; il est rendu ici, une seule fois.
func AjouterWebhook(ctx context.Context, d *app.Deps, u *app.Utilisateur, w Webhook, urlCible, secret string) (int64, string, error) {
	if err := w.valider(); err != nil {
		return 0, "", err
	}
	if err := validerURL(w.Type, urlCible); err != nil {
		return 0, "", err
	}
	var secretScelle []byte
	if w.Type == "json" {
		if secret == "" {
			secret = NouveauSecret()
		}
		var err error
		if secretScelle, err = d.Cles.Sceller([]byte(secret)); err != nil {
			return 0, "", err
		}
	} else {
		secret = ""
	}
	urlScellee, err := d.Cles.Sceller([]byte(urlCible))
	if err != nil {
		return 0, "", err
	}
	var parID *int64
	if u != nil {
		parID = &u.ID
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO webhooks (nom, type, url, secret, evenements, langue, actif, cree_par, cree_le) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		w.Nom, w.Type, urlScellee, secretScelle, joindre(w.Evenements), w.Langue, parID, time.Now().Unix())
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", err
	}
	ecrireJournal(ctx, d, u, "notifications.audit.webhook_added", w.Nom)
	return id, secret, nil
}

// ModifierWebhook change le nom et les événements d'une cible ; une URL ou
// un secret vide reste inchangé. Le type et la langue (celle du créateur,
// figée à la création) ne changent pas : w.Langue est ignoré.
func ModifierWebhook(ctx context.Context, d *app.Deps, u *app.Utilisateur, w Webhook, urlCible, secret string) error {
	var typ string
	err := d.DB.QueryRowContext(ctx, `SELECT type, langue FROM webhooks WHERE id = ?`, w.ID).Scan(&typ, &w.Langue)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWebhookInconnu
	}
	if err != nil {
		return err
	}
	w.Type = typ
	if err := w.valider(); err != nil {
		return err
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET nom = ?, evenements = ? WHERE id = ?`,
		w.Nom, joindre(w.Evenements), w.ID); err != nil {
		return err
	}
	if urlCible != "" {
		if err := validerURL(typ, urlCible); err != nil {
			return err
		}
		scellee, err := d.Cles.Sceller([]byte(urlCible))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET url = ? WHERE id = ?`, scellee, w.ID); err != nil {
			return err
		}
	}
	if secret != "" && typ == "json" {
		scelle, err := d.Cles.Sceller([]byte(secret))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE webhooks SET secret = ? WHERE id = ?`, scelle, w.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, "notifications.audit.webhook_updated", w.Nom)
	return nil
}

// DesactiverWebhook arrête les envois vers une cible, sans rien effacer.
func DesactiverWebhook(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	return activer(ctx, d, u, id, false)
}

// ReactiverWebhook reprend les envois vers une cible désactivée.
func ReactiverWebhook(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) error {
	return activer(ctx, d, u, id, true)
}

func activer(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, actif bool) error {
	var nom string
	if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM webhooks WHERE id = ?`, id).Scan(&nom); errors.Is(err, sql.ErrNoRows) {
		return ErrWebhookInconnu
	} else if err != nil {
		return err
	}
	var desactive any
	action := "notifications.audit.webhook_enabled"
	if !actif {
		desactive, action = time.Now().Unix(), "notifications.audit.webhook_disabled"
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE webhooks SET actif = ?, desactive_le = ? WHERE id = ?`, actif, desactive, id); err != nil {
		return err
	}
	ecrireJournal(ctx, d, u, action, nom)
	return nil
}

// cible est une cible de webhook prête à l'envoi : URL et secret ouverts.
type cible struct {
	Webhook
	url, secret string
}

// lireCible rend la cible id avec son URL et son secret déchiffrés.
func lireCible(ctx context.Context, d *app.Deps, id int64) (cible, error) {
	var c cible
	var urlScellee, secretScelle []byte
	var evts string
	err := d.DB.QueryRowContext(ctx, `SELECT id, nom, type, langue, evenements, actif, url, secret FROM webhooks WHERE id = ?`, id).
		Scan(&c.ID, &c.Nom, &c.Type, &c.Langue, &evts, &c.Actif, &urlScellee, &secretScelle)
	if errors.Is(err, sql.ErrNoRows) {
		return cible{}, ErrWebhookInconnu
	}
	if err != nil {
		return cible{}, err
	}
	c.Evenements = separer(evts)
	b, err := d.Cles.Ouvrir(urlScellee)
	if err != nil {
		return cible{}, err
	}
	c.url = string(b)
	if len(secretScelle) > 0 {
		if b, err = d.Cles.Ouvrir(secretScelle); err != nil {
			return cible{}, err
		}
		c.secret = string(b)
	}
	return c, nil
}

// corpsJSON est la charge d'un webhook json générique.
type corpsJSON struct {
	Evenement   string            `json:"evenement"`
	Quand       string            `json:"quand"`
	Boitier     string            `json:"boitier"`
	Site        string            `json:"site"`
	Utilisateur string            `json:"utilisateur"`
	Acteur      string            `json:"acteur"`
	Detail      map[string]string `json:"detail"`
	Texte       string            `json:"texte"`
}

// carte est un message à présenter : ce qu'une cible Discord ou Slack
// affiche en titre, phrase, champs et lien.
type carte struct {
	Titre, Phrase string
	Details       []Detail
	Lien, Bouton  string
	Pied          string
	Ton           int
}

// couper borne s à n caractères.
func couper(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// corpsWebhook rend le corps à poster à une cible du type donné : une
// carte pour Discord et Slack, la charge j pour une cible json.
func corpsWebhook(typ string, j corpsJSON, k carte) []byte {
	var v any
	switch typ {
	case "discord":
		champs := []map[string]any{}
		for _, x := range k.Details {
			if len(champs) == 25 {
				break
			}
			champs = append(champs, map[string]any{"name": couper(x.Libelle, 256), "value": couper(x.Valeur, 1024), "inline": len([]rune(x.Valeur)) <= 40})
		}
		e := map[string]any{"title": couper(k.Titre, 256), "color": couleurs[k.Ton], "fields": champs}
		if k.Phrase != "" && k.Phrase != k.Titre {
			e["description"] = couper(k.Phrase, 4096)
		}
		if k.Lien != "" {
			e["url"] = k.Lien
		}
		if k.Pied != "" {
			e["footer"] = map[string]string{"text": k.Pied}
		}
		if j.Quand != "" {
			e["timestamp"] = j.Quand
		}
		v = map[string]any{"embeds": []any{e}}
	case "slack":
		// text : ce que montre la notification ; blocks : le message.
		blocs := []any{map[string]any{"type": "header", "text": map[string]any{"type": "plain_text", "text": couper(k.Titre, 150)}}}
		if k.Phrase != "" && k.Phrase != k.Titre {
			blocs = append(blocs, map[string]any{"type": "section", "text": map[string]any{"type": "plain_text", "text": couper(k.Phrase, 3000)}})
		}
		for debut := 0; debut < len(k.Details) && debut < 40; debut += 10 {
			var champs []any
			for _, x := range k.Details[debut:min(debut+10, len(k.Details))] {
				champs = append(champs, map[string]any{"type": "plain_text", "text": couper(x.Libelle+"\n"+x.Valeur, 2000)})
			}
			blocs = append(blocs, map[string]any{"type": "section", "fields": champs})
		}
		if k.Lien != "" {
			blocs = append(blocs, map[string]any{"type": "actions", "elements": []any{map[string]any{"type": "button",
				"text": map[string]any{"type": "plain_text", "text": couper(k.Bouton, 75)}, "url": k.Lien}}})
		}
		v = map[string]any{"text": k.Titre, "blocks": blocs}
	default:
		if j.Detail == nil {
			j.Detail = map[string]string{}
		}
		v = j
	}
	b, _ := json.Marshal(v)
	return b
}

// poster envoie corps à la cible ; pour une cible json, signe
// timestamp + "." + corps par HMAC-SHA256. Une réponse hors 2xx est une
// erreur.
func poster(ctx context.Context, c cible, corps []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(corps))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Relais")
	if c.Type == "json" && c.secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(c.secret))
		mac.Write([]byte(ts + "." + string(corps)))
		req.Header.Set("X-Relais-Timestamp", ts)
		req.Header.Set("X-Relais-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := clientWebhooks.Do(req)
	if err != nil {
		// L'URL (jeton Discord ou Slack compris) ne sort pas dans l'erreur.
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("notifications: webhook %d : %w", c.ID, ue.Err)
		}
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("notifications: webhook %d : HTTP %d", c.ID, res.StatusCode)
	}
	return nil
}

// TesterWebhook envoie directement, hors file, un message de test à la
// cible, dans sa langue ; 10 s au plus.
func TesterWebhook(ctx context.Context, d *app.Deps, id int64) error {
	c, err := lireCible(ctx, d, id)
	if err != nil {
		return err
	}
	ctx, annuler := context.WithTimeout(ctx, delaiTestWebhook)
	defer annuler()
	texte := i18n.T(c.Langue, "notifications.test.text")
	j := corpsJSON{Evenement: "test", Quand: time.Now().UTC().Format(time.RFC3339), Acteur: i18n.T(c.Langue, "notifications.actor.system"), Texte: texte}
	return poster(ctx, c, corpsWebhook(c.Type, j, carte{Titre: i18n.T(c.Langue, "notifications.test.subject"), Phrase: texte, Pied: i18n.T(c.Langue, "notifications.signature")}))
}
