package console

// The hub's command line to a declared address of a box (MCP step 3,
// internal/clirequests): the same path as the SSH terminal (a tcp stream
// of the box, the SSH client in the hub, the vault's secrets never
// leaving the hub), driven by aide.CLI instead of a browser. Telnet is
// accepted on a declared telnet address. Everything that can be refused
// in the hub is refused before any stream: box, rights, declared
// connection, host key, credential. Unlike a human's first session, a
// host key is never trusted on first use here: a human must have
// connected once. The session is recorded raw, like a human's.

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/scrub"
)

// Refusals of OpenCLI. Their text never quotes the device nor a secret.
var (
	ErrCLINotFound      = errors.New("console: cli: box not found")
	ErrCLIForbidden     = errors.New("console: cli: not allowed on this site")
	ErrCLIOffline       = errors.New("console: cli: box offline")
	ErrCLIAgentOutdated = errors.New("console: cli: box agent too old")
	ErrCLINotDeclared   = errors.New("console: cli: connection not declared on the box")
	// ErrCLIHostKey: the host key changed, waits for an admin, or was never
	// retained by a human session.
	ErrCLIHostKey     = errors.New("console: cli: host key not trusted")
	ErrCLICredential  = errors.New("console: cli: credential not usable on this box")
	ErrCLIUnsupported = errors.New("console: cli: platform not supported on this connection")
	ErrCLIUnreachable = errors.New("console: cli: device unreachable")
	ErrCLIAuth        = errors.New("console: cli: authentication refused")
)

const (
	// Size of the pseudo-terminal: wide, so that lines are rarely cut.
	cliCols, cliRows = 200, 50
	// cliMaxSetup bounds the output of a pager command.
	cliMaxSetup = 1 << 16
)

var (
	// cliLogin bounds the identification and the learning of the prompt.
	cliLogin = 30 * time.Second
	// cliLinuxPrompt: the generic prompt of a Linux shell.
	cliLinuxPrompt = regexp.MustCompile(`[$#] *$`)
)

// CLITarget designates a device's command line.
type CLITarget struct {
	BoxID        int64
	Connection   string // "ssh:<address>" or "telnet:<address>", declared on the box
	CredentialID int64  // vault credential within the box's scope
	Platform     cliguard.Platform
	Reason       string // motif of journal.credential_used ("mcp c-…")
}

// CLISession is an open command line, one command at a time.
type CLISession struct {
	cli    *aide.CLI
	values []string // secrets to scrub; cleared by Close

	mu        sync.Mutex
	rec       *enregistrement
	closers   []io.Closer
	closed    bool
	sessionID int64
}

// OpenCLI opens the command line of target for u (its rights are
// checked: site seen, acting on it, ssh.declare): stream through the box,
// SSH with the retained host key or telnet, identification and enable
// with the vault credential, the exact prompt learned, the pager turned
// off. Linux over SSH: no identification beyond SSH. Telnet to Linux or
// Comware: ErrCLIUnsupported. Errors are the ErrCLI… values, possibly
// wrapped.
func OpenCLI(ctx context.Context, d *app.Deps, u *app.Utilisateur, target CLITarget) (*CLISession, error) {
	kind, address, ok := strings.Cut(target.Connection, ":")
	addr, err := netip.ParseAddr(address)
	if !ok || (kind != "ssh" && kind != "telnet") || err != nil || addr.Zone() != "" || addr.String() != address {
		return nil, ErrCLINotDeclared
	}
	c := Cible{BoitierID: target.BoxID, Type: kind, Port: target.Connection}
	var site *int64
	var version string
	err = d.DB.QueryRowContext(ctx, `SELECT nom, site_id, IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`,
		target.BoxID).Scan(&c.Boitier, &site, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCLINotFound
	}
	if err != nil {
		return nil, err
	}
	if !auth.PeutVoirSite(u, site) {
		return nil, ErrCLINotFound
	}
	if !auth.PeutAgir(u, site) || !u.Peut(droits.SSHDeclare) {
		return nil, ErrCLIForbidden
	}
	if kind == "telnet" && (target.Platform == cliguard.Linux || target.Platform == cliguard.Comware) {
		return nil, ErrCLIUnsupported
	}

	var declared connexions.AdresseSSH
	if kind == "ssh" {
		if declared, err = connexions.AdresseDeclaree(ctx, d, target.BoxID, target.Connection); errors.Is(err, connexions.ErrInconnue) {
			return nil, ErrCLINotDeclared
		} else if err != nil {
			return nil, err
		}
		if declared.CleHote == "" || declared.CleVue != "" {
			return nil, ErrCLIHostKey
		}
	} else {
		l, err := connexions.Liste(ctx, d, target.BoxID)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(l, func(x connexions.Connexion) bool { return x.Type == "telnet" && x.Valeur == target.Connection })
		if i < 0 {
			return nil, ErrCLINotDeclared
		}
		declared = connexions.AdresseSSH{Adresse: addr, Port: l[i].Port, Nom: l[i].Nom}
	}
	c.NomPort = declared.Nom
	if target.CredentialID <= 0 {
		return nil, ErrCLICredential
	}
	preview, err := identifiants.ApercuPour(ctx, d, target.BoxID, "", target.CredentialID)
	if errors.Is(err, identifiants.ErrRefuse) {
		return nil, ErrCLICredential
	}
	if err != nil {
		return nil, err
	}
	if kind == "ssh" && preview.Utilisateur == "" {
		return nil, ErrCLICredential
	}
	if agentproto.AgentSansConnexions(version) {
		return nil, ErrCLIAgentOutdated
	}
	if !d.Agents.EnLigne(target.BoxID) {
		return nil, ErrCLIOffline
	}

	dest := netip.AddrPortFrom(addr, uint16(declared.Port))
	if kind == "ssh" {
		c.ssh = &paramSSH{adresse: dest, idIdentifiant: target.CredentialID, apercu: preview}
	}
	octx, cancel := context.WithTimeout(ctx, delaiOuverture)
	tcp, err := d.Agents.OuvrirFlux(octx, target.BoxID, agentproto.OuvrirFlux{Type: agentproto.TypeTCP,
		Cible: agentproto.CibleAdresse(dest.Addr(), dest.Port())})
	cancel()
	if err != nil {
		log.Printf("console: cli %s (box %d): %v", dest, target.BoxID, err)
		return nil, ErrCLIUnreachable
	}
	rec, _ := nouvelEnregistrement(d, c, u, cliCols, cliRows)
	s := &CLISession{rec: rec, closers: []io.Closer{tcp}}
	conn := &connFlux{Flux: tcp, distante: net.TCPAddrFromAddrPort(dest)}

	var secrets map[string]string
	defer func() { clear(secrets) }()
	var transport io.ReadWriteCloser
	if kind == "ssh" {
		transport, secrets, err = s.openSSH(ctx, d, u, c, declared, conn, target)
	} else {
		if secrets, err = identifiants.SecretsPour(ctx, d, u, target.BoxID, "", target.CredentialID, target.Reason); err != nil {
			log.Printf("console: cli %s (box %d): credential: %v", dest, target.BoxID, err)
			err = ErrCLICredential
		}
		transport = conn
	}
	if err != nil {
		s.Close(context.Background())
		return nil, err
	}
	for _, k := range []string{agentproto.ChampPass, agentproto.ChampEnable, agentproto.ChampSNMP, agentproto.ChampCleSSH} {
		if v := secrets[k]; v != "" {
			s.values = append(s.values, v)
		}
	}
	// The device may print another credential of the box's scope (its
	// configuration, a neighbour's key): the scrubber knows them all.
	scope, err := identifiants.ScopeValues(ctx, d, target.BoxID)
	if err != nil {
		s.Close(context.Background())
		return nil, err
	}
	s.values = append(s.values, scope...)
	if kind == "ssh" {
		s.cli = aide.NewCLI("ssh", transport)
	} else {
		s.cli = aide.NewTelnetCLI(transport.(net.Conn), s.record)
	}
	if v := secrets[agentproto.ChampSNMP]; v != "" {
		s.cli.Mask(v)
	}
	for _, l := range strings.Split(secrets[agentproto.ChampCleSSH], "\n") {
		if l = strings.TrimSpace(l); l != "" {
			s.cli.Mask(l)
		}
	}
	if err := s.start(kind, target.Platform, secrets); err != nil {
		s.Close(context.Background())
		return nil, err
	}
	return s, nil
}

// start identifies the session, learns its prompt and turns the pager
// off.
func (s *CLISession) start(kind string, p cliguard.Platform, secrets map[string]string) error {
	generic := (*regexp.Regexp)(nil)
	switch {
	case p == cliguard.Linux:
		generic = cliLinuxPrompt
	case kind == "ssh" && p == cliguard.Comware:
		// Already identified by SSH; no enable on Comware.
	default:
		ident := map[string]string{agentproto.ChampUser: secrets[agentproto.ChampUser], agentproto.ChampPass: secrets[agentproto.ChampPass],
			agentproto.ChampEnable: secrets[agentproto.ChampEnable]}
		err := s.cli.Login(ident, cliLogin)
		clear(ident)
		if errors.Is(err, aide.ErrIdentifiantRefuse) {
			return ErrCLIAuth
		}
		if err != nil {
			return ErrCLIUnreachable
		}
	}
	if _, err := s.cli.LearnPrompt(generic, cliLogin); err != nil {
		return ErrCLIUnreachable
	}
	for _, cmd := range cliguard.PagerCommands(p) {
		if _, err := s.cli.Run(cmd, false, cliLogin, cliMaxSetup); err != nil {
			return ErrCLIUnreachable
		}
	}
	return nil
}

// openSSH runs the SSH handshake over conn and opens a shell on a
// pseudo-terminal: the host key must be the retained one, the secrets are
// only unsealed once it is checked. Returns the shell's transport, its
// output recorded, and the secrets.
func (s *CLISession) openSSH(ctx context.Context, d *app.Deps, u *app.Utilisateur, c Cible, declared connexions.AdresseSSH,
	conn *connFlux, target CLITarget) (io.ReadWriteCloser, map[string]string, error) {
	var secrets map[string]string
	var keyRefused, vaultRefused bool
	user := c.ssh.apercu.Utilisateur
	dest := c.ssh.adresse.String()
	hostKey := func(_ string, _ net.Addr, k ssh.PublicKey) error {
		text := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
		if text != declared.CleHote {
			keyRefused = true
			if err := connexions.NoterCleVue(ctx, d, declared.ID, text); err != nil {
				log.Printf("console: cli %s: seen key: %v", dest, err)
			}
			cliJournal(d, u, c.BoitierID, "console.audit.ssh_host_key_changed", dest+" · "+connexions.Empreinte(declared.CleHote)+" → "+ssh.FingerprintSHA256(k))
			return errCleChangee
		}
		v, err := identifiants.SecretsPour(ctx, d, u, c.BoitierID, "", target.CredentialID, target.Reason)
		if err != nil {
			log.Printf("console: cli %s (box %d): credential: %v", dest, c.BoitierID, err)
			vaultRefused = true
			return errCoffre
		}
		secrets = v
		return nil
	}
	var methods []ssh.AuthMethod
	if c.ssh.apercu.Cle {
		methods = append(methods, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			k, err := ssh.ParsePrivateKey([]byte(secrets[agentproto.ChampCleSSH]))
			if err != nil {
				return nil, errCleIllisible
			}
			return []ssh.Signer{k}, nil
		}))
	}
	if c.ssh.apercu.MotDePasse {
		methods = append(methods, ssh.PasswordCallback(func() (string, error) { return secrets[agentproto.ChampPass], nil }))
		rounds := 0
		methods = append(methods, ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
			if rounds++; rounds > toursClavier {
				return nil, errors.New("console: too many questions")
			}
			answers := make([]string, len(questions))
			for i := range questions {
				answers[i] = secrets[agentproto.ChampPass]
				if echos[i] {
					answers[i] = user
				}
			}
			return answers, nil
		}))
	}
	algos := algorithmesSSH()
	cfg := &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: algos.KeyExchanges, Ciphers: algos.Ciphers, MACs: algos.MACs},
		User:              user,
		Auth:              methods,
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: algosPourCle(declared.CleHote),
	}
	timer := time.AfterFunc(delaiPoignee, func() { conn.Close() })
	cc, chans, reqs, err := ssh.NewClientConn(conn, dest, cfg)
	timer.Stop()
	if err != nil {
		clear(secrets)
		switch {
		case keyRefused:
			return nil, nil, ErrCLIHostKey
		case vaultRefused:
			return nil, nil, ErrCLICredential
		case secrets != nil && strings.Contains(err.Error(), "unable to authenticate"):
			return nil, nil, ErrCLIAuth
		}
		return nil, nil, ErrCLIUnreachable
	}
	client := ssh.NewClient(cc, chans, reqs)
	s.mu.Lock()
	s.closers = append(s.closers, client)
	s.mu.Unlock()
	if l := anciensNegocies(cc.(ssh.AlgorithmsConnMetadata).Algorithms()); len(l) > 0 {
		cliJournal(d, u, c.BoitierID, "console.audit.ssh_legacy", dest+" · "+strings.Join(l, ", "))
	}
	fail := func() (io.ReadWriteCloser, map[string]string, error) {
		clear(secrets)
		return nil, nil, ErrCLIUnreachable
	}
	session, err := client.NewSession()
	if err != nil {
		return fail()
	}
	s.mu.Lock()
	s.closers = append(s.closers, session)
	s.mu.Unlock()
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := session.RequestPty("vt100", cliRows, cliCols, modes); err != nil {
		return fail()
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return fail()
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return fail()
	}
	session.Stderr = io.Discard
	if err := session.Shell(); err != nil {
		return fail()
	}
	return &recordedStream{r: stdout, w: stdin, s: s}, secrets, nil
}

// record keeps a piece of the device's output in the session recording.
func (s *CLISession) record(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.rec != nil {
		s.rec.sortie(p)
	}
}

// recordedStream is the transport of an SSH shell, its output recorded.
type recordedStream struct {
	r io.Reader
	w io.Writer
	s *CLISession
}

func (t *recordedStream) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.s.record(p[:n])
	return n, err
}

func (t *recordedStream) Write(p []byte) (int, error) { return t.w.Write(p) }
func (t *recordedStream) Close() error                { return t.s.closeTransport() }

// Run runs one command line: see aide.CLI.Run. After ErrPasswordPrompt,
// ErrConfirmPrompt, ErrUnknownPrompt or ErrTimeout, the session is out of
// step: close it.
func (s *CLISession) Run(cmd string, acceptPrompts bool, timeout time.Duration, maxBytes int) (aide.Output, error) {
	return s.cli.Run(cmd, acceptPrompts, timeout, maxBytes)
}

// Scrubber returns a new scrubber of this session's output: it also masks
// the values of every credential the hub could use through the box (the
// session's included). Each output needs its own (a key block spans
// lines).
func (s *CLISession) Scrubber() *scrub.Scrubber {
	s.mu.Lock()
	defer s.mu.Unlock()
	return scrub.New(s.values...)
}

// closeTransport closes the shell, the SSH client and the stream.
func (s *CLISession) closeTransport() error {
	s.mu.Lock()
	l := s.closers
	s.closers = nil
	s.mu.Unlock()
	for i := len(l) - 1; i >= 0; i-- {
		l[i].Close()
	}
	return nil
}

// Close ends the session and its recording; no effect the second time.
func (s *CLISession) Close(ctx context.Context) error {
	if s.cli != nil {
		s.cli.Close()
	}
	s.closeTransport()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	clear(s.values)
	s.values = nil
	if s.rec == nil {
		return nil
	}
	err := s.rec.clore(ctx)
	s.sessionID = s.rec.id
	return err
}

// SessionID returns the sessions_terminal row of the recording, once
// closed; 0 if nothing was exchanged.
func (s *CLISession) SessionID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func cliJournal(d *app.Deps, u *app.Utilisateur, boxID int64, action, detail string) {
	if err := journal.Ecrire(context.Background(), d.DB, &u.ID, u.Nom, &boxID, action, detail); err != nil {
		log.Printf("console: journal: %v", err)
	}
}
