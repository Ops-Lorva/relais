package notifications

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// fauxSMTP is a test mail server: STARTTLS with a test certificate, AUTH
// PLAIN (refused if refuser), messages recorded.
type fauxSMTP struct {
	adresse netip.AddrPort
	tls     *tls.Config
	racines *x509.CertPool
	refuser bool

	mu       sync.Mutex
	messages []messageRecu
	recu     chan struct{}
}

type messageRecu struct {
	De, A   string
	Donnees string
	TLS     bool
}

func certificatTest(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	cle, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	modele := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "faux smtp"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, modele, modele, &cle.PublicKey, cle)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	racines := x509.NewCertPool()
	racines.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: cle}}}, racines
}

func nouveauFauxSMTP(t *testing.T, refuser bool) *fauxSMTP {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fauxSMTP{adresse: netip.MustParseAddrPort(l.Addr().String()), refuser: refuser, recu: make(chan struct{}, 16)}
	f.tls, f.racines = certificatTest(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.servir(c)
		}
	}()
	return f
}

func (f *fauxSMTP) servir(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	tp := textproto.NewConn(c)
	chiffre := false
	tp.PrintfLine("220 faux.example.test ESMTP")
	var m messageRecu
	for {
		ligne, err := tp.ReadLine()
		if err != nil {
			return
		}
		verbe, reste, _ := strings.Cut(ligne, " ")
		switch strings.ToUpper(verbe) {
		case "EHLO", "HELO":
			if chiffre {
				tp.PrintfLine("250-faux.example.test")
				tp.PrintfLine("250 AUTH PLAIN")
			} else {
				tp.PrintfLine("250-faux.example.test")
				tp.PrintfLine("250 STARTTLS")
			}
		case "STARTTLS":
			tp.PrintfLine("220 go ahead")
			tc := tls.Server(c, f.tls)
			if tc.Handshake() != nil {
				return
			}
			c, chiffre = tc, true
			tp = textproto.NewConn(c)
		case "AUTH":
			_, b64, _ := strings.Cut(reste, " ")
			brut, _ := base64.StdEncoding.DecodeString(b64)
			if f.refuser || !strings.Contains(string(brut), "relais\x00mot-de-passe") {
				tp.PrintfLine("535 5.7.8 authentication failed")
				continue
			}
			tp.PrintfLine("235 2.7.0 ok")
		case "MAIL":
			m = messageRecu{De: strings.Trim(strings.TrimPrefix(reste, "FROM:"), "<> "), TLS: chiffre}
			tp.PrintfLine("250 ok")
		case "RCPT":
			m.A = strings.Trim(strings.TrimPrefix(reste, "TO:"), "<> ")
			tp.PrintfLine("250 ok")
		case "DATA":
			tp.PrintfLine("354 go")
			b, err := io.ReadAll(tp.DotReader())
			if err != nil {
				return
			}
			m.Donnees = string(b)
			f.mu.Lock()
			f.messages = append(f.messages, m)
			f.mu.Unlock()
			tp.PrintfLine("250 ok")
			f.recu <- struct{}{}
		case "QUIT":
			tp.PrintfLine("221 bye")
			return
		default:
			tp.PrintfLine("250 ok")
		}
	}
}

func (f *fauxSMTP) attendre(t *testing.T) messageRecu {
	t.Helper()
	select {
	case <-f.recu:
	case <-time.After(10 * time.Second):
		t.Fatal("aucun mail reçu")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.messages[len(f.messages)-1]
}

// configurerSMTP points the hub to the fake server, over STARTTLS, with
// its test certificate as root.
func configurerSMTP(t *testing.T, d *app.Deps, f *fauxSMTP) {
	t.Helper()
	ancien := racinesSMTP
	racinesSMTP = f.racines
	t.Cleanup(func() { racinesSMTP = ancien })
	c := ConfigSMTP{Hote: f.adresse.Addr().String(), Port: int(f.adresse.Port()), Securite: "starttls",
		Identifiant: "relais", MotDePasse: "mot-de-passe", Expediteur: "relais@example.test"}
	if err := EcrireSMTP(context.Background(), d, bruno, c); err != nil {
		t.Fatal(err)
	}
}

// lireMail decodes the headers and the body of a received message.
func lireMail(t *testing.T, m messageRecu) (sujet, corps string, entetes mail.Header) {
	t.Helper()
	msg, err := mail.ReadMessage(bufio.NewReader(strings.NewReader(m.Donnees)))
	if err != nil {
		t.Fatal(err)
	}
	sujet, err = new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	texte, _ := partiesMail(t, msg)
	return sujet, texte, msg.Header
}

// partiesMail returns the plain text and the formatted version of a mail,
// checking that it is well-formed.
func partiesMail(t *testing.T, msg *mail.Message) (texte, miseEnForme string) {
	t.Helper()
	typ, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	if typ == "text/plain" {
		b, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
		if err != nil {
			t.Fatal(err)
		}
		return string(b), ""
	}
	if typ != "multipart/alternative" {
		t.Fatalf("type %q", typ)
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	for {
		// NextPart decodes the quoted-printable.
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		pt, pp, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if !strings.EqualFold(pp["charset"], "utf-8") {
			t.Errorf("partie %s : charset %q", pt, pp["charset"])
		}
		switch pt {
		case "text/plain":
			texte = string(b)
		case "text/html":
			miseEnForme = string(b)
		}
	}
	if texte == "" || miseEnForme == "" {
		t.Fatalf("parties : texte %d octets, html %d octets", len(texte), len(miseEnForme))
	}
	return texte, miseEnForme
}

// TestMailInvitationEspagnol: the invitation goes out in the invitee's
// language, over STARTTLS, with its headers and the link.
func TestMailInvitationEspagnol(t *testing.T) {
	d := banc(t)
	f := nouveauFauxSMTP(t, false)
	configurerSMTP(t, d, f)
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	Demarrer(ctx, d)
	lien := "https://relais.example.test/invite/abc"
	if ok, err := EnvoyerInvitation(ctx, d, 2, lien); err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	m := f.attendre(t)
	if m.A != "lea@example.test" || m.De != "relais@example.test" || !m.TLS {
		t.Errorf("enveloppe : %+v", m)
	}
	sujet, corps, h := lireMail(t, m)
	if sujet != "[Relais] Invitación a Relais" {
		t.Errorf("sujet %q", sujet)
	}
	if !strings.Contains(corps, "invitado") || !strings.Contains(corps, lien) {
		t.Errorf("corps :\n%s", corps)
	}
	if !strings.HasPrefix(h.Get("Subject"), "=?") || h.Get("Date") == "" || !strings.HasSuffix(h.Get("Message-Id"), "@relais.example.test>") ||
		!strings.HasPrefix(h.Get("Content-Type"), "multipart/alternative") {
		t.Errorf("en-têtes : %v", h)
	}
	msg, _ := mail.ReadMessage(strings.NewReader(m.Donnees))
	if _, miseEnForme := partiesMail(t, msg); !strings.Contains(miseEnForme, ` href="`+lien+`"`) || !strings.Contains(miseEnForme, "Elegir mi contraseña") ||
		!strings.Contains(miseEnForme, `lang="es"`) {
		t.Errorf("version mise en forme :\n%s", miseEnForme)
	}
	attendreQue(t, func() bool { return compter(t, d, `SELECT COUNT(*) FROM envois WHERE envoye_le IS NOT NULL`) == 1 })
}

// TestSMTPAuthRefusee: a refused authentication is recorded and the
// sending rescheduled.
func TestSMTPAuthRefusee(t *testing.T) {
	d := banc(t)
	configurerSMTP(t, d, nouveauFauxSMTP(t, true))
	ctx := context.Background()
	if ok, err := EnvoyerInvitation(ctx, d, 2, "https://relais.example.test/invite/abc"); err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	h := &horloge{t: time.Now().Add(time.Second)}
	s := nouveauService(d)
	s.maintenant = h.maintenant
	s.traiter(ctx)
	s.attendre()
	var essais, prochain int64
	var erreur string
	d.DB.QueryRow(`SELECT essais, prochain_le, IFNULL(derniere_erreur, '') FROM envois`).Scan(&essais, &prochain, &erreur)
	if essais != 1 || prochain != h.maintenant().Add(30*time.Second).Unix() || !strings.Contains(erreur, "535") {
		t.Fatalf("essais %d, prochain %d, erreur %q", essais, prochain, erreur)
	}
	if err := TesterSMTP(ctx, d, "bruno@example.test"); err == nil || !strings.Contains(err.Error(), "535") {
		t.Errorf("test : %v", err)
	}
}

// TestTesterSMTP: direct sending, outside the queue; the password is
// sealed and read back; an empty password leaves it unchanged.
func TestTesterSMTP(t *testing.T) {
	d := banc(t)
	f := nouveauFauxSMTP(t, false)
	configurerSMTP(t, d, f)
	ctx := context.Background()
	if err := TesterSMTP(ctx, d, "bruno@example.test"); err != nil {
		t.Fatal(err)
	}
	m := f.attendre(t)
	if m.A != "bruno@example.test" {
		t.Errorf("destinataire %q", m.A)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois`); n != 0 {
		t.Errorf("%d envoi(s) en file", n)
	}
	var brut []byte
	d.DB.QueryRow(`SELECT valeur FROM reglages WHERE cle = 'smtp_mdp' AND chiffre = 1`).Scan(&brut)
	if len(brut) == 0 || strings.Contains(string(brut), "mot-de-passe") {
		t.Error("mot de passe SMTP en clair ou absent")
	}
	c, err := LireSMTP(ctx, d)
	if err != nil || c.MotDePasse != "mot-de-passe" || c.Port != int(f.adresse.Port()) {
		t.Fatalf("%+v %v", c, err)
	}
	c.MotDePasse, c.Expediteur = "", "hub@example.test"
	if err := EcrireSMTP(ctx, d, bruno, c); err != nil {
		t.Fatal(err)
	}
	if c, _ := LireSMTP(ctx, d); c.MotDePasse != "mot-de-passe" || c.Expediteur != "hub@example.test" {
		t.Errorf("après modification : %+v", c)
	}
	if !SMTPConfigure(ctx, d) {
		t.Error("SMTP non configuré")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM meta WHERE cle = 'reglages_version'`); n != 0 {
		t.Error("version des réglages des boîtiers touchée")
	}
	for _, mauvais := range []ConfigSMTP{
		{Hote: "smtp.example.test", Port: 0, Securite: "starttls", Expediteur: "a@example.test"},
		{Hote: "smtp.example.test", Port: 587, Securite: "ssl", Expediteur: "a@example.test"},
		{Hote: "smtp.example.test", Port: 587, Securite: "tls", Expediteur: "pas une adresse"},
	} {
		if err := EcrireSMTP(ctx, d, bruno, mauvais); err == nil {
			t.Errorf("accepté : %+v", mauvais)
		}
	}
}
