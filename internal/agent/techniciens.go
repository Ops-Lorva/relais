package agent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// Technicians' files, in the state folder (0600).
const (
	fichierTechniciens = "techniciens.json"
	fichierClePIN      = "pin_cle.bin" // box key of the wrapped hashes
	fichierEssais      = "pin_essais.json"
	fichierVerrouPIN   = "pin_essais.lock"
)

// PIN attempt limits (decision 3 of milestone 2, revised by F5 of the v1
// audit):
//   - per identifier and source address: locked, delay doubled up to
//     blocageMax;
//   - per source address, all identifiers: likewise;
//   - per identifier, all addresses: slowed down, delay doubled up to
//     ralentiIdentifiant only. An attacker who changes address at each
//     attempt makes at most echecsAvantBlocage + 1 h /
//     ralentiIdentifiant = 65 attempts per hour against an identifier;
//     the legitimate technician, from another address, waits at most
//     ralentiIdentifiant, never blocageMax;
//   - global ceiling: beyond echecsGlobal failures within the window, an
//     attempt, from any address, waits ralentiGlobal after the last
//     failure; the box slows down, it never locks itself;
//   - known pair (v1 acceptance test): an address that has succeeded in
//     an entry with this identifier within oubliConnue is only held back
//     by its pair and its address, not by the identifier nor the global
//     ceiling: under attack, the technician gets in without waiting. Its
//     failures count like the others (identifier, global): no budget is
//     given back, except to whoever shares the address (same NAT), who
//     has that of the pair and the address.
//
// A counter only goes away once expired (oubliIdentifiant without
// failure, lockout over): with the table full, an address or a pair
// without a counter is slowed down as at the global ceiling, never reset.
const (
	echecsAvantBlocage = 5                // per identifier, from an address; per identifier
	echecsSource       = 10               // per address, all identifiers
	blocageInitial     = 30 * time.Second // doubled at each new failure
	blocageMax         = 15 * time.Minute
	ralentiIdentifiant = time.Minute // ceiling of the per-identifier delay
	echecsGlobal       = 20          // all addresses, over fenetreGlobale
	fenetreGlobale     = time.Hour
	ralentiGlobal      = 30 * time.Second
	oubliIdentifiant   = 24 * time.Hour      // counter without attempts
	oubliConnue        = 30 * 24 * time.Hour // known pair without entry
	// maxEntrees bounds the counters kept per pair and per address.
	maxEntrees = 256
	// seauxInconnus: unknown identifiers share these counters, spread by a
	// salt specific to the box: the table stays bounded, and an unknown one
	// is slowed down like a known one (no oracle).
	seauxInconnus = 64
)

// ErrTropDEssais: the identifier or the box is locked for a while.
var ErrTropDEssais = errors.New("trop d'essais, réessayer plus tard")

// Techniciens is the list of technicians received from the hub, kept in
// techniciens.json.
type Techniciens struct {
	dossier string

	mu    sync.Mutex
	liste agentproto.Techniciens
}

// ChargerTechniciens reads techniciens.json; empty list if it does not
// exist.
func ChargerTechniciens(dossier string) (*Techniciens, error) {
	t := &Techniciens{dossier: dossier}
	l, err := lireTechniciens(dossier)
	if err != nil {
		return nil, err
	}
	t.liste = l
	return t, nil
}

func lireTechniciens(dossier string) (agentproto.Techniciens, error) {
	var l agentproto.Techniciens
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierTechniciens))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	err = json.Unmarshal(b, &l)
	return l, err
}

// Stocker replaces the list with m. The box key of a wrapped list is kept
// apart (fichierClePIN), never in the list.
func (t *Techniciens) Stocker(m agentproto.Techniciens) error {
	if m.Cle != "" {
		cle, err := base64.StdEncoding.DecodeString(m.Cle)
		if err != nil || len(cle) != pin.TailleCleBoitier {
			return errors.New("clé du boîtier illisible")
		}
		if err := agentclient.EcrireFichier(filepath.Join(t.dossier, fichierClePIN), cle); err != nil {
			return err
		}
		m.Cle, m.Enveloppe = "", true
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := agentclient.EcrireFichier(filepath.Join(t.dossier, fichierTechniciens), append(b, '\n')); err != nil {
		return err
	}
	t.liste = m
	return nil
}

// Liste returns the known technicians.
func (t *Techniciens) Liste() []agentproto.Technicien {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]agentproto.Technicien(nil), t.liste.Liste...)
}

// Version returns the version of the list.
func (t *Techniciens) Version() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.liste.Version
}

// Gerer handles the hub's techniciens message: stores the list and
// acknowledges it through envoyer.
func (t *Techniciens) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var l agentproto.Techniciens
	if err := m.Lire(&l); err != nil {
		return err
	}
	if err := t.Stocker(l); err != nil {
		return err
	}
	ok, err := agentproto.Nouveau(agentproto.TTechniciensOK, agentproto.TechniciensOK{Version: l.Version})
	if err != nil {
		return err
	}
	return envoyer(ok)
}

// essais is the state of the attempt limits, in pin_essais.json. The
// counters of an earlier agent (identifiants, boitier) are ignored.
type essais struct {
	// Paires: identifier (lower case) and source address, "id source".
	Paires  map[string]*compteur `json:"paires"`
	Sources map[string]*compteur `json:"sources"`
	// Global: times of the failures of the last window, all addresses.
	Global []int64 `json:"global"`
	// ParIdentifiant: known identifier (lower case), or "?n" for bucket n of
	// the unknown identifiers (cleIdentifiant).
	ParIdentifiant map[string]*compteur `json:"par_identifiant"`
	Sel            []byte               `json:"sel"`
	// Connues: pairs ("id source") that succeeded in an entry, time of the
	// last one, at most maxEntrees.
	Connues map[string]int64 `json:"connues"`
}

// compteur: consecutive failures, end of lockout and last failure (Unix
// s).
type compteur struct {
	Echecs  int   `json:"echecs"`
	Jusqua  int64 `json:"jusqua"`
	Dernier int64 `json:"dernier"`
}

// cleSource returns the key of a source address: the IPv4 address, the
// /64 of an IPv6; otherwise the origin (local console, socket).
func cleSource(source, origine string) string {
	a, err := netip.ParseAddr(source)
	if err != nil {
		if source != "" {
			return source
		}
		return origine
	}
	a = a.Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// cleIdentifiant returns the key of the per-identifier counter: cle if it
// is known to the list, otherwise one of seauxInconnus, chosen by the
// salt.
func (e *essais) cleIdentifiant(liste agentproto.Techniciens, cle string) string {
	for _, t := range liste.Liste {
		if strings.ToLower(t.Identifiant) == cle {
			return cle
		}
	}
	h := hmac.New(sha256.New, e.Sel)
	h.Write([]byte(cle))
	return "?" + strconv.Itoa(int(binary.BigEndian.Uint32(h.Sum(nil))%seauxInconnus))
}

// EntrerTechnicien checks the PIN of the typed identifier against its
// hash only and writes the entry or the refusal into the event queue. An
// unknown identifier costs a dummy hash and receives the same refusal as
// a wrong PIN (UtilisateurID 0, no name). source is the address of the
// workstation (web page, SSH), empty or a name for the console. The
// attempt limits (per identifier and address, per address, global
// ceiling) are kept under lock in pin_essais.json: they hold from one
// process to another.
func EntrerTechnicien(dossier, identifiant, p, origine, source string, maintenant time.Time) (agentproto.ModeTechnicien, error) {
	saisi := strings.TrimSpace(identifiant)
	cle := strings.ToLower(saisi)
	src := cleSource(source, origine)
	paire := cle + " " + src
	mt := agentproto.ModeTechnicien{Identifiant: saisi, Action: "refus", Origine: origine, Quand: maintenant.Unix()}

	liberer, err := verrouFichier(dossier, fichierVerrouPIN)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	defer liberer()
	e, err := lireEssais(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	liste, err := lireTechniciens(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	ident := e.cleIdentifiant(liste, cle)
	if e.retenu(paire, src, ident, maintenant) {
		return agentproto.ModeTechnicien{}, ErrTropDEssais
	}

	tech, ok := verifier(liste, lireClePIN(dossier, liste), cle, p)
	if ok {
		// A success only clears the pair's failures: those of the address and of
		// the identifier remain, a known account does not give back attempts
		// against the others.
		delete(e.Paires, paire)
		e.connaitre(paire, maintenant)
		mt.Action, mt.UtilisateurID, mt.Nom = "entree", tech.UtilisateurID, tech.Nom
	} else {
		e.echec(paire, src, ident, maintenant)
	}
	if err := ecrireEssais(dossier, e, maintenant); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	s, err := OuvrirSpool(dossier)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	m, err := agentproto.Nouveau(agentproto.TTechnicien, mt)
	if err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	if err := s.Ajouter(m); err != nil {
		return agentproto.ModeTechnicien{}, err
	}
	return mt, nil
}

// empreintePIN is pin.Empreinte, replaceable by the tests.
var empreintePIN = pin.Empreinte

// lireClePIN returns the box key of a wrapped list, nil otherwise or if
// it is missing (no PIN is then accepted).
func lireClePIN(dossier string, liste agentproto.Techniciens) []byte {
	if !liste.Enveloppe {
		return nil
	}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierClePIN))
	if err != nil || len(b) != pin.TailleCleBoitier {
		return nil
	}
	return b
}

// verifier computes a single hash: the identifier's, or a dummy one of
// the same cost if it is unknown. A wrapped list is compared with the box
// key cleBoitier; without it, nothing is accepted.
func verifier(liste agentproto.Techniciens, cleBoitier []byte, cle, p string) (agentproto.Technicien, bool) {
	var tech *agentproto.Technicien
	for i := range liste.Liste {
		if strings.ToLower(liste.Liste[i].Identifiant) == cle {
			tech = &liste.Liste[i]
			break
		}
	}
	kdf, attendue := factice(liste)
	if tech != nil {
		if e, err := base64.StdEncoding.DecodeString(tech.Empreinte); err == nil {
			kdf, attendue = tech.KDF, e
		}
	}
	// A malformed PIN costs the same computation, on a valid PIN.
	essai, valide := p, pin.Valide(p)
	if !valide {
		essai = "000000"
	}
	calculee, err := empreintePIN(essai, kdf)
	if err != nil {
		calculee = nil
	}
	sansCle := false
	if liste.Enveloppe {
		sansCle = cleBoitier == nil
		calculee = pin.Envelopper(cleBoitier, calculee)
	}
	ok := pin.Egal(calculee, attendue) && valide && tech != nil && err == nil && !sansCle
	if !ok {
		return agentproto.Technicien{}, false
	}
	return *tech, true
}

// factice returns parameters of the same cost as those of the list, with
// a random salt, and a hash that no PIN gives in practice.
func factice(liste agentproto.Techniciens) (pin.Parametres, []byte) {
	kdf, err := pin.Nouveaux()
	if err != nil {
		kdf = pin.Parametres{Algo: pin.AlgoArgon2id, Sel: make([]byte, 16), Memoire: 19456, Temps: 2, Parallele: 1}
	}
	if len(liste.Liste) > 0 {
		ref := liste.Liste[0].KDF
		kdf.Algo, kdf.Memoire, kdf.Temps, kdf.Parallele = ref.Algo, ref.Memoire, ref.Temps, ref.Parallele
	}
	attendue := make([]byte, 32)
	rand.Read(attendue)
	return kdf, attendue
}

// retenu says whether an attempt of the pair from src, for identifier
// ident, must wait: pair, address or identifier locked; or global
// ceiling reached, or pair or address without a counter in a full table,
// and the box's last failure too recent.
func (e *essais) retenu(paire, src, ident string, maintenant time.Time) bool {
	n := maintenant.Unix()
	// Known pair, which has a counter or room to have one: its counters only
	// (without a possible counter, it would be unlimited).
	if q, ok := e.Connues[paire]; ok && n-q <= int64(oubliConnue/time.Second) &&
		(e.Paires[paire] != nil || len(e.Paires) < maxEntrees) && (e.Sources[src] != nil || len(e.Sources) < maxEntrees) {
		for _, c := range []*compteur{e.Paires[paire], e.Sources[src]} {
			if c != nil && c.Jusqua > n {
				return true
			}
		}
		return false
	}
	for _, c := range []*compteur{e.Paires[paire], e.Sources[src], e.ParIdentifiant[ident]} {
		if c != nil && c.Jusqua > n {
			return true
		}
	}
	pleine := (e.Paires[paire] == nil && len(e.Paires) >= maxEntrees) ||
		(e.Sources[src] == nil && len(e.Sources) >= maxEntrees)
	if !pleine && e.recents(n) < echecsGlobal {
		return false
	}
	return len(e.Global) > 0 && n-e.Global[len(e.Global)-1] < int64(ralentiGlobal/time.Second)
}

// connaitre records the successful entry of the pair; with the table
// full, the oldest known pair is forgotten (it loses its own budget,
// gains none).
func (e *essais) connaitre(paire string, maintenant time.Time) {
	if _, ok := e.Connues[paire]; !ok && len(e.Connues) >= maxEntrees {
		ancien, q := "", int64(0)
		for c, v := range e.Connues {
			if ancien == "" || v < q {
				ancien, q = c, v
			}
		}
		delete(e.Connues, ancien)
	}
	e.Connues[paire] = maintenant.Unix()
}

// recents counts the global failures of the window.
func (e *essais) recents(n int64) int {
	k := 0
	for _, q := range e.Global {
		if n-q < int64(fenetreGlobale/time.Second) {
			k++
		}
	}
	return k
}

// echec counts a failure for the pair, the address, the identifier and
// the global ceiling, and sets the lockouts, delay doubled at each
// failure beyond the threshold. With the table full, a pair or an address
// without a counter does not get one: they stay slowed down by retenu.
func (e *essais) echec(paire, src, ident string, maintenant time.Time) {
	compter(e.Paires, paire, echecsAvantBlocage, blocageMax, maintenant)
	compter(e.Sources, src, echecsSource, blocageMax, maintenant)
	compter(e.ParIdentifiant, ident, echecsAvantBlocage, ralentiIdentifiant, maintenant)
	e.Global = append(e.Global, maintenant.Unix())
}

func compter(m map[string]*compteur, cle string, seuil int, plafond time.Duration, maintenant time.Time) {
	c := m[cle]
	if c == nil {
		if len(m) >= maxEntrees {
			return
		}
		c = &compteur{}
		m[cle] = c
	}
	c.Echecs++
	c.Dernier = maintenant.Unix()
	if c.Echecs >= seuil {
		duree := blocageInitial
		for i := seuil; i < c.Echecs && duree < plafond; i++ {
			duree *= 2
		}
		c.Jusqua = maintenant.Add(min(duree, plafond)).Unix()
	}
}

func lireEssais(dossier string) (*essais, error) {
	e := &essais{}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierEssais))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, e); err != nil {
			return nil, err
		}
	}
	if e.Paires == nil {
		e.Paires = map[string]*compteur{}
	}
	if e.Sources == nil {
		e.Sources = map[string]*compteur{}
	}
	if e.ParIdentifiant == nil {
		e.ParIdentifiant = map[string]*compteur{}
	}
	if e.Connues == nil {
		e.Connues = map[string]int64{}
	}
	if len(e.Sel) == 0 {
		e.Sel = make([]byte, 16)
		rand.Read(e.Sel)
	}
	return e, nil
}

// ecrireEssais forgets the expired counters, then writes the state. No
// running counter is forgotten: counting no longer creates any beyond
// maxEntrees.
func ecrireEssais(dossier string, e *essais, maintenant time.Time) error {
	n := maintenant.Unix()
	for _, m := range []map[string]*compteur{e.Paires, e.Sources, e.ParIdentifiant} {
		for cle, c := range m {
			if c.Jusqua <= n && n-c.Dernier > int64(oubliIdentifiant/time.Second) {
				delete(m, cle)
			}
		}
	}
	for c, q := range e.Connues {
		if n-q > int64(oubliConnue/time.Second) {
			delete(e.Connues, c)
		}
	}
	recents := e.Global[:0]
	for _, q := range e.Global {
		if n-q < int64(fenetreGlobale/time.Second) {
			recents = append(recents, q)
		}
	}
	// Beyond the ceiling, all that counts is that it is reached.
	if len(recents) > 2*echecsGlobal {
		recents = recents[len(recents)-2*echecsGlobal:]
	}
	e.Global = recents
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, fichierEssais), b)
}
