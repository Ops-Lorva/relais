package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

const (
	// periodeOuvrier: the worker looks at the queue at each addition and at
	// least every 5 s.
	periodeOuvrier = 5 * time.Second
	// envoisParalleles bounds the simultaneous sendings: a slow target only
	// occupies one.
	envoisParalleles = 4
	// essaisMax: beyond it, the sending is abandoned.
	essaisMax = 8
	// delaiEnvoi bounds a sending of the queue.
	delaiEnvoi = 30 * time.Second
	// attenteHorsLigne: boitier.hors_ligne is only sent if the box has not
	// come back in the meantime.
	attenteHorsLigne = 2 * time.Minute
	// lotOuvrier bounds the sendings read per pass.
	lotOuvrier = 64
)

// delaiReessai returns the wait before the attempt following the n-th
// failure: 30 s × 2ⁿ⁻¹, capped at 1 h.
func delaiReessai(n int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < n && d < time.Hour; i++ {
		d *= 2
	}
	return min(d, time.Hour)
}

// charge is the sealed content of a sending.
type charge struct {
	A         string `json:"a,omitempty"` // mail: address
	Sujet     string `json:"sujet,omitempty"`
	Texte     string `json:"texte,omitempty"`
	HTML      string `json:"html,omitempty"` // mail: formatted version
	WebhookID int64  `json:"webhook,omitempty"`
	Corps     []byte `json:"corps,omitempty"` // webhook: body to post
}

// service holds a hub's sending queue: subscription to the bus, queueing,
// worker.
type service struct {
	d              *app.Deps
	maintenant     func() time.Time
	delaiHorsLigne time.Duration

	reveil   chan struct{}
	places   chan struct{}
	enCours  sync.WaitGroup
	mu       sync.Mutex
	attentes map[int64]bool // sendings in progress
	// annonces: boxes whose boitier.hors_ligne was told. boitier.en_ligne
	// is told only for them, or for a box away longer than the offline
	// delay (Detail["absent"], seconds): a return, not every connection
	// (a blip shorter than the delay, a restart of the hub).
	annonces map[int64]bool
}

func nouveauService(d *app.Deps) *service {
	return &service{
		d:              d,
		maintenant:     time.Now,
		delaiHorsLigne: attenteHorsLigne,
		reveil:         make(chan struct{}, 1),
		places:         make(chan struct{}, envoisParalleles),
		attentes:       map[int64]bool{},
		annonces:       map[int64]bool{},
	}
}

// services links each started hub to its service, so that the package's
// functions wake up its worker.
var (
	servicesMu sync.Mutex
	services   = map[*app.Deps]*service{}
)

func serviceDe(d *app.Deps) *service {
	servicesMu.Lock()
	defer servicesMu.Unlock()
	return services[d]
}

// reveiller signals to the worker that a sending is waiting; never
// blocks.
func (s *service) reveiller() {
	if s == nil {
		return
	}
	select {
	case s.reveil <- struct{}{}:
	default:
	}
}

// mettreEnFile adds a sending, sealed payload, to be done at once.
func mettreEnFile(ctx context.Context, d *app.Deps, quand time.Time, canal, cibleEnvoi, evenement string, c charge) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	scellee, err := d.Cles.Sceller(b)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO envois (canal, cible, evenement, charge, cree_le, prochain_le) VALUES (?, ?, ?, ?, ?, ?)`,
		canal, cibleEnvoi, evenement, scellee, quand.Unix(), quand.Unix()); err != nil {
		return err
	}
	serviceDe(d).reveiller()
	return nil
}

// mettreEnFileMail queues a mail for user dest.
func (s *service) mettreEnFileMail(ctx context.Context, dest destinataire, evenement, sujet, texte, miseEnForme string) error {
	return mettreEnFile(ctx, s.d, s.maintenant(), "mail", "utilisateur:"+strconv.FormatInt(dest.id, 10), evenement,
		charge{A: dest.email, Sujet: sujet, Texte: texte, HTML: miseEnForme})
}

// contexteEvenement reads the names of the box, of its site and of the
// subject.
func (s *service) contexteEvenement(ctx context.Context, e evenements.Evenement) (boitier, site, sujet string, err error) {
	if e.BoitierID != nil {
		err = s.d.DB.QueryRowContext(ctx, `SELECT b.nom, IFNULL(s.nom, '') FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id WHERE b.id = ?`,
			*e.BoitierID).Scan(&boitier, &site)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return
		}
	}
	if e.SujetID != nil {
		err = s.d.DB.QueryRowContext(ctx, `SELECT nom FROM utilisateurs WHERE id = ?`, *e.SujetID).Scan(&sujet)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return
		}
	}
	return boitier, site, sujet, nil
}

// dansFuseau returns e with its time in the hub's time zone
// (reglages.FuseauNotifications): rediger writes its dates in e.Quand's
// zone.
func (s *service) dansFuseau(ctx context.Context, e evenements.Evenement) evenements.Evenement {
	if !e.Quand.IsZero() {
		e.Quand = e.Quand.In(reglages.FuseauNotifications(ctx, s.d))
	}
	return e
}

// mettreEnFileWebhook queues the event for target id, written in its
// language.
func (s *service) mettreEnFileWebhook(ctx context.Context, id int64, e evenements.Evenement) error {
	e = s.dansFuseau(ctx, e)
	c, err := lireCible(ctx, s.d, id)
	if err != nil {
		return err
	}
	boitier, site, sujet, err := s.contexteEvenement(ctx, e)
	if err != nil {
		return err
	}
	titre, texte := message(c.Langue, e, boitier, site, sujet)
	_, phrase, details := rediger(c.Langue, e, boitier, site, sujet)
	k := carte{Titre: titre, Phrase: phrase, Details: details, Ton: ton(e.Type), Bouton: i18n.T(c.Langue, "notifications.open"), Pied: i18n.T(c.Langue, "notifications.signature")}
	if s.d.Cfg.URLPublique != "" {
		k.Lien = strings.TrimSuffix(s.d.Cfg.URLPublique, "/") + lien(e)
		texte += "\n" + k.Lien
	}
	acteur := e.Acteur
	if acteur == "" {
		acteur = i18n.T(c.Langue, "notifications.actor.system")
	}
	quand := e.Quand
	if quand.IsZero() {
		quand = s.maintenant()
	}
	j := corpsJSON{Evenement: string(e.Type), Quand: quand.UTC().Format(time.RFC3339), Boitier: boitier, Site: site,
		Utilisateur: sujet, Acteur: acteur, Detail: e.Detail, Texte: texte}
	return mettreEnFile(ctx, s.d, s.maintenant(), "webhook", "webhook:"+strconv.FormatInt(id, 10), string(e.Type),
		charge{WebhookID: id, Corps: corpsWebhook(c.Type, j, k)})
}

// recevoir handles an event from the bus: boitier.hors_ligne waits for
// its delay, boitier.en_ligne is kept for a box told offline, the rest is
// queued at once.
func (s *service) recevoir(ctx context.Context, e evenements.Evenement) error {
	if e.Type == evenements.BoitierHorsLigne && e.BoitierID != nil {
		id := *e.BoitierID
		if s.delaiHorsLigne <= 0 {
			s.annoncer(id, true)
			return s.distribuer(ctx, e)
		}
		time.AfterFunc(s.delaiHorsLigne, func() {
			if ctx.Err() != nil || s.d.Agents.EnLigne(id) {
				return
			}
			s.annoncer(id, true)
			if err := s.distribuer(ctx, e); err != nil {
				log.Printf("notifications: %s : %v", e.Type, err)
			}
		})
		return nil
	}
	if e.Type == evenements.BoitierEnLigne && e.BoitierID != nil {
		// Told offline, or away longer than the offline delay (the hub may
		// have restarted since it told so): a return.
		absent, _ := strconv.ParseInt(e.Detail["absent"], 10, 64)
		dit := s.annoncer(*e.BoitierID, false)
		if !dit && (s.delaiHorsLigne <= 0 || time.Duration(absent)*time.Second < s.delaiHorsLigne) {
			return nil
		}
	}
	// utilisateur.droits without a detail only closes sessions
	// (internal/acces): nothing to tell anyone.
	if e.Type == evenements.UtilisateurDroits && e.Detail["nom"] == "" {
		return nil
	}
	return s.distribuer(ctx, e)
}

// annoncer records that box id was told offline (hors) or back, and
// returns whether it was told offline before.
func (s *service) annoncer(id int64, hors bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	avant := s.annonces[id]
	if hors {
		s.annonces[id] = true
	} else {
		delete(s.annonces, id)
	}
	return avant
}

// distribuer queues the event for each recipient (if mail is configured)
// and each subscribed target. An event outside the catalog (internal) is
// never notified.
func (s *service) distribuer(ctx context.Context, e evenements.Evenement) error {
	if _, ok := evenements.Definir(e.Type); !ok {
		return nil
	}
	e = s.dansFuseau(ctx, e)
	var errs []error
	if SMTPConfigure(ctx, s.d) {
		ds, err := s.destinataires(ctx, e)
		if err != nil {
			return err
		}
		boitier, site, sujet, err := s.contexteEvenement(ctx, e)
		if err != nil {
			return err
		}
		for _, dest := range ds {
			titre, texte := message(dest.langue, e, boitier, site, sujet)
			_, phrase, details := rediger(dest.langue, e, boitier, site, sujet)
			adresse := ""
			if s.d.Cfg.URLPublique != "" {
				adresse = strings.TrimSuffix(s.d.Cfg.URLPublique, "/") + lien(e)
			}
			errs = append(errs, s.mettreEnFileMail(ctx, dest, string(e.Type), titre, texte+pied(dest.langue, s.d.Cfg.URLPublique, lien(e)),
				htmlMail(dest.langue, titre, phrase, details, ton(e.Type), adresse, i18n.T(dest.langue, "notifications.open"), "")))
		}
	}
	ws, err := ListerWebhooks(ctx, s.d)
	if err != nil {
		return err
	}
	for _, w := range ws {
		if w.Actif && slices.Contains(w.Evenements, e.Type) {
			errs = append(errs, s.mettreEnFileWebhook(ctx, w.ID, e))
		}
	}
	return errors.Join(errs...)
}

// boucle runs the worker until the end of ctx.
func (s *service) boucle(ctx context.Context) {
	t := time.NewTicker(periodeOuvrier)
	defer t.Stop()
	for {
		s.traiter(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.reveil:
		case <-t.C:
		}
	}
}

// envoi is a row of the queue.
type envoi struct {
	id                int64
	canal, cible, evt string
	scellee           []byte
	essais            int
}

// traiter launches the due sendings, within the limit of free slots,
// without waiting for their end.
func (s *service) traiter(ctx context.Context) {
	rows, err := s.d.DB.QueryContext(ctx, `SELECT id, canal, cible, IFNULL(evenement, ''), charge, essais FROM envois
		WHERE envoye_le IS NULL AND abandonne_le IS NULL AND prochain_le <= ? ORDER BY prochain_le, id LIMIT ?`,
		s.maintenant().Unix(), lotOuvrier)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("notifications: file : %v", err)
		}
		return
	}
	var dus []envoi
	for rows.Next() {
		var e envoi
		if err := rows.Scan(&e.id, &e.canal, &e.cible, &e.evt, &e.scellee, &e.essais); err != nil {
			log.Printf("notifications: file : %v", err)
			break
		}
		dus = append(dus, e)
	}
	rows.Close()
	for _, e := range dus {
		s.mu.Lock()
		pris := s.attentes[e.id]
		s.mu.Unlock()
		if pris {
			continue
		}
		select {
		case s.places <- struct{}{}:
		default:
			return // all busy: the end of a sending will wake up the worker
		}
		s.mu.Lock()
		s.attentes[e.id] = true
		s.mu.Unlock()
		s.enCours.Add(1)
		go func() {
			defer s.enCours.Done()
			s.executer(ctx, e)
			s.mu.Lock()
			delete(s.attentes, e.id)
			s.mu.Unlock()
			<-s.places
			s.reveiller()
		}()
	}
}

// attendre waits for the end of the launched sendings.
func (s *service) attendre() { s.enCours.Wait() }

// executer does a sending and records its outcome.
func (s *service) executer(ctx context.Context, e envoi) {
	err := s.envoyer(ctx, e)
	maintenant := s.maintenant()
	if err == nil {
		if _, err := s.d.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE envois SET envoye_le = ?, essais = essais + 1, derniere_erreur = NULL WHERE id = ?`,
			maintenant.Unix(), e.id); err != nil {
			log.Printf("notifications: envoi %d : %v", e.id, err)
		}
		return
	}
	essais := e.essais + 1
	if essais >= essaisMax {
		if _, err2 := s.d.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE envois SET essais = ?, abandonne_le = ?, derniere_erreur = ? WHERE id = ?`,
			essais, maintenant.Unix(), err.Error(), e.id); err2 != nil {
			log.Printf("notifications: envoi %d : %v", e.id, err2)
		}
		ecrireJournal(context.WithoutCancel(ctx), s.d, nil, "notifications.audit.abandoned", e.cible+" · "+e.evt)
		return
	}
	if _, err2 := s.d.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE envois SET essais = ?, prochain_le = ?, derniere_erreur = ? WHERE id = ?`,
		essais, maintenant.Add(delaiReessai(essais)).Unix(), err.Error(), e.id); err2 != nil {
		log.Printf("notifications: envoi %d : %v", e.id, err2)
	}
}

// envoyer opens the payload and hands it to the mail server or to the
// target.
func (s *service) envoyer(ctx context.Context, e envoi) error {
	b, err := s.d.Cles.Ouvrir(e.scellee)
	if err != nil {
		return err
	}
	var c charge
	if err := json.Unmarshal(b, &c); err != nil {
		return err
	}
	ctx, annuler := context.WithTimeout(ctx, delaiEnvoi)
	defer annuler()
	switch e.canal {
	case "mail":
		conf, err := LireSMTP(ctx, s.d)
		if err != nil {
			return err
		}
		return envoyerMail(ctx, conf, c.A, composerMail(conf.Expediteur, c.A, c.Sujet, c.Texte, c.HTML, s.d.Cfg.URLPublique, s.maintenant()))
	case "webhook":
		w, err := lireCible(ctx, s.d, c.WebhookID)
		if err != nil {
			return err
		}
		if !w.Actif {
			return fmt.Errorf("notifications: webhook %d désactivé", w.ID)
		}
		return poster(ctx, w, c.Corps)
	}
	return fmt.Errorf("notifications: canal %q inconnu", e.canal)
}
