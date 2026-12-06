package executions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// Listes « source: script » : lues sur le boîtier par lister (run.sh
// --lister <champ>), 10 s au plus, gardées 15 min pour le lancement.

// fraicheurListe : au-delà, une liste lue est relue.
const fraicheurListe = 15 * time.Minute

type cleListe struct {
	boitierID     int64
	script, champ string // « slug version », id du champ
}

// listeLue est une liste lue sur le boîtier, ou son erreur.
type listeLue struct {
	options []formulaire.Option
	erreur  string
	le      time.Time
}

// recevoirListe rend la réponse à un lister en attente.
func (h *hub) recevoirListe(boitierID int64, m agentproto.Message) {
	var l agentproto.Liste
	if err := m.Lire(&l); err != nil {
		return
	}
	h.mu.Lock()
	ch := h.listes[listerID(boitierID, l.ID)]
	h.mu.Unlock()
	if ch != nil {
		select {
		case ch <- l:
		default:
		}
	}
}

func listerID(boitierID int64, id string) string {
	return strings.Join([]string{id, "@", itoa(boitierID)}, "")
}

// lire rend les listes des champs source: script de m : celles lues il y a
// moins de 15 min, sinon relues sur le boîtier (en parallèle, delaiListe
// au plus) si relire. Erreurs par champ : message à montrer avec
// « Relire ».
func (h *hub) lireListes(ctx context.Context, boitierID int64, slug, version string, m manifeste.Manifeste, relire bool) (map[string][]formulaire.Option, map[string]string) {
	listes, erreurs := map[string][]formulaire.Option{}, map[string]string{}
	var mu sync.Mutex
	var g sync.WaitGroup
	for _, p := range m.Parametres {
		if p.Source != "script" {
			continue
		}
		cle := cleListe{boitierID, slug + " " + version, p.ID}
		h.mu.Lock()
		lue, ok := h.lues[cle]
		h.mu.Unlock()
		if ok && time.Since(lue.le) < fraicheurListe {
			listes[p.ID], erreurs[p.ID] = lue.options, lue.erreur
			continue
		}
		if !relire {
			continue
		}
		g.Add(1)
		go func(champ string) {
			defer g.Done()
			lue := h.lister(ctx, boitierID, slug, version, champ)
			mu.Lock()
			listes[champ], erreurs[champ] = lue.options, lue.erreur
			mu.Unlock()
			if lue.erreur == "" {
				h.mu.Lock()
				h.lues[cle] = lue
				h.mu.Unlock()
			}
		}(p.ID)
	}
	g.Wait()
	for k, v := range erreurs {
		if v == "" {
			delete(erreurs, k)
		}
	}
	return listes, erreurs
}

// lister envoie lister au boîtier et attend sa liste.
func (h *hub) lister(ctx context.Context, boitierID int64, slug, version, champ string) listeLue {
	id := nouvelID()
	ch := make(chan agentproto.Liste, 1)
	cle := listerID(boitierID, id)
	h.mu.Lock()
	h.listes[cle] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.listes, cle)
		h.mu.Unlock()
	}()
	if err := h.envoyer(boitierID, agentproto.TListerValeurs, agentproto.Lister{ID: id, Script: slug, Version: version, Champ: champ}); err != nil {
		return listeLue{erreur: i18n.TC(ctx, "executions.list.offline")}
	}
	attente := time.NewTimer(delaiListe)
	defer attente.Stop()
	select {
	case l := <-ch:
		if l.Erreur != "" {
			return listeLue{erreur: l.Erreur}
		}
		return listeLue{options: optionsListe(l.Valeurs), le: time.Now()}
	case <-attente.C:
		return listeLue{erreur: i18n.TC(ctx, "executions.list.timeout")}
	case <-ctx.Done():
		return listeLue{erreur: i18n.TC(ctx, "executions.list.timeout")}
	}
}

// optionsListe lit les valeurs de --lister : une chaîne, ou
// {"valeur", "libelle", "groupe"}.
func optionsListe(valeurs []json.RawMessage) []formulaire.Option {
	var l []formulaire.Option
	for _, v := range valeurs {
		var s string
		if json.Unmarshal(v, &s) == nil {
			if s != "" {
				l = append(l, formulaire.Option{Valeur: s, Libelle: s})
			}
			continue
		}
		var o struct{ Valeur, Libelle, Groupe string }
		if json.Unmarshal(v, &o) != nil || o.Valeur == "" {
			continue
		}
		if o.Libelle == "" {
			o.Libelle = o.Valeur
		}
		l = append(l, formulaire.Option{Valeur: o.Valeur, Libelle: o.Libelle, Groupe: o.Groupe})
	}
	return l
}

// lectureEquipement : la connexion choisie dont les listes source
// interfaces et vlans viennent (lectures), et si une lecture y est gardée.
type lectureEquipement struct {
	connexion string
	lue       bool
}

// champs rend le formulaire de m sur le boîtier b pour u : contexte de
// formulaire.Construire (ports, connexions, fichiers, identifiants,
// destinations si m.Depose, listes déjà lues, listes lues en direct sur
// la connexion choisie, sinon sur la seule proposée), puis les fichiers
// d'un champ filtré (filtre: <type>) réduits à ce type.
func (h *hub) champs(ctx context.Context, u *app.Utilisateur, b boitier, m manifeste.Manifeste, listes map[string][]formulaire.Option, connexion string) ([]formulaire.Champ, lectureEquipement, error) {
	var lu lectureEquipement
	if listes == nil {
		listes = map[string][]formulaire.Option{}
	}
	c := formulaire.Contexte{Listes: listes, ModeTechnicien: true}
	var err error
	if c.Ports, err = ports(ctx, h.d, b.ID); err != nil {
		return nil, lu, err
	}
	if c.Connexions, c.Declarees, err = h.connexions(ctx, u, b); err != nil {
		return nil, lu, err
	}
	c.CoffrePartout = identifiants.CoffrePermis(u, false)
	fichiers, err := fichiersTypes(ctx, h.d, u)
	if err != nil {
		return nil, lu, err
	}
	types := map[string]string{}
	for _, f := range fichiers {
		c.Fichiers = append(c.Fichiers, f.Option)
		types[f.Valeur] = f.typ
	}
	c.Identifiants = identifiantsDe(ctx, h.d, u, b.ID, c.Ports)
	if c.InterfacesBoitier, err = interfacesBoitier(ctx, h.d, b); err != nil {
		return nil, lu, err
	}
	if m.Depose {
		c.Destinations, c.DestinationDefaut, err = bibliotheque.Destinations(ctx, h.d, u, b.ID)
		if err != nil {
			return nil, lu, err
		}
	}
	champs := formulaire.Construire(m, c)
	if formulaire.LuesSurEquipement(m) {
		lu = h.listesEquipement(b, m, &c, formulaire.ConnexionChoisie(champs, connexion))
		champs = formulaire.Construire(m, c)
	}
	for i, ch := range champs {
		if ch.Type != "fichier" || ch.Filtre == "" {
			continue
		}
		// Le filtre du manifeste est un type libre (« ios ») ; le fichier
		// porte le type de la bibliothèque (« Image système »).
		cible := bibliotheque.TypeBibliotheque(ch.Filtre)
		var garde []formulaire.Option
		for _, o := range ch.Options {
			if strings.EqualFold(types[o.Valeur], ch.Filtre) || (cible != "Autre" && types[o.Valeur] == cible) {
				garde = append(garde, o)
			}
		}
		champs[i].Options = garde
	}
	return champs, lu, nil
}

// listesEquipement remplit, dans c, les listes des champs source
// interfaces et vlans de m et l'heure de leur lecture, lues en direct sur
// la connexion (« Lire », gardées en mémoire 15 min) ; sans lecture, ces
// champs restent des saisies libres validées.
func (h *hub) listesEquipement(b boitier, m manifeste.Manifeste, c *formulaire.Contexte, connexion string) lectureEquipement {
	lu := lectureEquipement{connexion: connexion}
	if connexion == "" {
		return lu
	}
	l, ok := h.lect.lue(b.ID, connexion)
	if !ok {
		return lu
	}
	lu.lue = true
	c.Lectures = map[string]time.Time{}
	for _, p := range m.Parametres {
		switch p.Source {
		case formulaire.SourceInterfaces:
			c.Listes[p.ID] = formulaire.OptionsInterfaces(l.interfaces, p.Filtre)
		case formulaire.SourceVLANs:
			c.Listes[p.ID] = formulaire.OptionsVLANs(l.vlans)
		default:
			continue
		}
		c.Lectures[p.ID] = l.le
	}
	return lu
}

// interfacesBoitier rend les interfaces réseau que le boîtier en ligne a
// remontées dans son état (formulaire.OptionInterface) ; nil hors ligne
// ou d'un agent qui ne les remonte pas : les paramètres « interface du
// boîtier » restent une saisie libre.
func interfacesBoitier(ctx context.Context, d *app.Deps, b boitier) ([]formulaire.Option, error) {
	if !b.EnLigne {
		return nil, nil
	}
	var brut string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(reseau_json, '') FROM boitiers WHERE id = ?`, b.ID).Scan(&brut); err != nil {
		return nil, err
	}
	var r agentproto.Reseau
	if json.Unmarshal([]byte(brut), &r) != nil || len(r.Interfaces) == 0 {
		return nil, nil
	}
	l := make([]formulaire.Option, 0, len(r.Interfaces))
	for _, i := range r.Interfaces {
		l = append(l, formulaire.OptionInterface(i.Nom, i.Adresses))
	}
	return l, nil
}

// ports rend les ports console du boîtier, avec leur nom affiché
// (connexions.Liste : nom choisi, sinon nom lu).
func ports(ctx context.Context, d *app.Deps, boitierID int64) ([]formulaire.Option, error) {
	l, err := connexions.Liste(ctx, d, boitierID)
	if err != nil {
		return nil, err
	}
	groupe := i18n.TC(ctx, "executions.group.ports")
	var opts []formulaire.Option
	for _, c := range l {
		if c.Type != "console" {
			continue
		}
		id := strings.TrimPrefix(c.Valeur, "console:")
		libelle := id
		if nom := nomPropre(c); nom != "" {
			libelle += " · " + nom
		}
		opts = append(opts, formulaire.Option{Valeur: id, Libelle: libelle, Groupe: groupe})
	}
	return opts, nil
}

// nomPropre rend le nom choisi ou lu de la connexion, "" sans nom.
func nomPropre(c connexions.Connexion) string {
	if c.NomChoisi != "" {
		return c.NomChoisi
	}
	return c.NomLu
}

// adressesRecentes : connexions réseau saisies récemment proposées.
const adressesRecentes = 5

// connexions rend les connexions réseau proposées : les adresses
// déclarées sur le boîtier (connexions.Liste, avec leur nom ; ses consoles
// sont déjà dans Ports), puis les hôtes du dernier scan avec SSH ou telnet
// ouvert et les connexions récentes de u sur ce boîtier ; et les valeurs
// déclarées (declarees), seules cibles d'un identifiant du coffre hors
// admin. Aucun inventaire.
func (h *hub) connexions(ctx context.Context, u *app.Utilisateur, b boitier) ([]formulaire.Option, []string, error) {
	var l []formulaire.Option
	decl, err := declarees(ctx, h.d, b)
	if err != nil {
		return nil, nil, err
	}
	ajouter := func(valeur, libelle, groupe string) {
		if !slices.ContainsFunc(l, func(o formulaire.Option) bool { return o.Valeur == valeur }) {
			l = append(l, formulaire.Option{Valeur: valeur, Libelle: libelle, Groupe: groupe})
		}
	}
	liste, err := connexions.Liste(ctx, h.d, b.ID)
	if err != nil {
		return nil, nil, err
	}
	groupe := i18n.TC(ctx, "executions.group.equipment")
	for _, c := range liste {
		if c.Type == "console" {
			continue
		}
		libelle := c.Adresse
		if nom := nomPropre(c); nom != "" {
			libelle += " · " + nom
		}
		ajouter(c.Valeur, libelle, groupe)
	}
	for _, v := range decl {
		_, adresse, _ := strings.Cut(v, ":")
		ajouter(v, adresse, groupe)
	}
	groupe = i18n.TC(ctx, "executions.group.scan")
	for _, x := range dernierScan(ctx, h.d, b.ID) {
		a, err := netip.ParseAddr(x.IP)
		if err != nil {
			continue
		}
		libelle := a.String()
		if x.Nom != "" {
			libelle += " · " + x.Nom
		}
		if slices.Contains(x.Ports, 22) {
			ajouter("ssh:"+a.String(), libelle+" · SSH", groupe)
		}
		if slices.Contains(x.Ports, 23) {
			ajouter("telnet:"+a.String(), libelle+" · telnet", groupe)
		}
	}
	return h.recentes(ctx, u, b, l, decl)
}

// recentes ajoute à l les connexions réseau récentes de u sur le boîtier
// (adressesRecentes au plus, hors celles déjà proposées) et rend la liste
// avec decl.
func (h *hub) recentes(ctx context.Context, u *app.Utilisateur, b boitier, l []formulaire.Option, decl []string) ([]formulaire.Option, []string, error) {
	rows, err := h.d.DB.QueryContext(ctx, `SELECT connexion FROM executions WHERE boitier_id = ? AND lance_par = ?
		AND (connexion LIKE 'ssh:%' OR connexion LIKE 'telnet:%') ORDER BY debut DESC, rowid DESC LIMIT 50`, b.ID, u.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	groupe := i18n.TC(ctx, "executions.group.recent")
	n := 0
	for rows.Next() && n < adressesRecentes {
		var cx string
		if err := rows.Scan(&cx); err != nil {
			return nil, nil, err
		}
		if !slices.ContainsFunc(l, func(o formulaire.Option) bool { return o.Valeur == cx }) {
			l = append(l, formulaire.Option{Valeur: cx, Libelle: cx, Groupe: groupe})
			n++
		}
	}
	return l, decl, rows.Err()
}

// dernierScan rend les hôtes du dernier scan réussi du boîtier (outils).
func dernierScan(ctx context.Context, d *app.Deps, boitierID int64) []agentproto.HoteScan {
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT resultat FROM outils_executions WHERE boitier_id = ? AND type = 'scan'
		AND resultat IS NOT NULL AND erreur IS NULL ORDER BY fini_le DESC, rowid DESC LIMIT 1`, boitierID).Scan(&scelle)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("executions: dernier scan du boîtier %d : %v", boitierID, err)
		}
		return nil
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return nil
	}
	var r agentproto.ResultatOutil
	if json.Unmarshal(clair, &r) != nil {
		return nil
	}
	return r.Hotes
}

// fichiersProposes borne les fichiers proposés par un champ fichier.
const fichiersProposes = 500

// fichierOption est un fichier de la bibliothèque visible, avec son type.
type fichierOption struct {
	formulaire.Option
	typ string
}

// fichiersTypes rend les fichiers de la bibliothèque et des dossiers de
// site que u voit (Groupe : leur dossier), avec leur type.
func fichiersTypes(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]fichierOption, error) {
	affiche, err := bibliotheque.NomsAffiches(ctx, d)
	if err != nil {
		return nil, err
	}
	filtre, args := bibliotheque.FiltreDossiers(u, "d")
	rows, err := d.DB.QueryContext(ctx, `SELECT f.id, IFNULL(f.nom, ''), IFNULL(f.type, ''),
		COALESCE(NULLIF(d.nom, ''), (SELECT nom FROM sites WHERE id = d.site_id), ''), d.id, IFNULL(d.parent_id, 0), d.sensible,
		IFNULL((SELECT p.parent_id IS NULL AND p.site_id IS NOT NULL FROM dossiers p WHERE p.id = d.parent_id), 0)
		FROM fichiers f JOIN dossiers d ON d.id = f.dossier_id
		WHERE `+filtre+` ORDER BY d.nom, f.nom LIMIT `+itoa(fichiersProposes), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []fichierOption
	for rows.Next() {
		var id, dossier, parent int64
		var sensible, sousRacine bool
		var f fichierOption
		if err := rows.Scan(&id, &f.Libelle, &f.typ, &f.Groupe, &dossier, &parent, &sensible, &sousRacine); err != nil {
			return nil, err
		}
		f.Groupe = affiche(dossier, parent, f.Groupe, sensible, sousRacine)
		f.Valeur = itoa(id)
		l = append(l, f)
	}
	return l, rows.Err()
}

// identifiantsDe rend les identifiants proposés : ceux du boîtier, puis
// ceux de chaque port (le plus précis d'abord), sans doublon.
func identifiantsDe(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, ports []formulaire.Option) []formulaire.Option {
	var l []formulaire.Option
	ajouter := func(opts []formulaire.Option) {
		for _, o := range opts {
			if !slices.ContainsFunc(l, func(x formulaire.Option) bool { return x.Valeur == o.Valeur }) {
				l = append(l, o)
			}
		}
	}
	for _, p := range ports {
		o, _ := identifiants.Choisir(ctx, d, u, boitierID, p.Valeur)
		ajouter(o)
	}
	o, _ := identifiants.Choisir(ctx, d, u, boitierID, "")
	ajouter(o)
	return l
}
