package notifications

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/url"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// delaiTestSMTP borne l'envoi direct d'un mail de test.
const delaiTestSMTP = 15 * time.Second

// racinesSMTP sont les autorités acceptées pour le TLS du serveur de
// mail ; nil = celles du système. Remplacées par les tests.
var racinesSMTP *x509.CertPool

var errSMTPAbsent = errors.New("notifications: aucun serveur de mail configuré")

// composerMail rend un message texte brut UTF-8 en quoted-printable, sujet
// préfixé de « [Relais] » et encodé (RFC 2047), daté, avec un Message-ID
// sur l'hôte public du hub.
func composerMail(de, a, sujet, texte, urlPublique string, quand time.Time) []byte {
	hote := "relais.invalid"
	if u, err := url.Parse(urlPublique); err == nil && u.Hostname() != "" {
		hote = u.Hostname()
	}
	alea := make([]byte, 12)
	rand.Read(alea)
	var b bytes.Buffer
	for _, e := range [][2]string{
		{"From", de},
		{"To", a},
		{"Subject", mime.QEncoding.Encode("utf-8", "[Relais] "+sujet)},
		{"Date", quand.Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(alea) + "@" + hote + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=UTF-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		b.WriteString(e[0] + ": " + e[1] + "\r\n")
	}
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	qp.Write(bytes.ReplaceAll([]byte(texte), []byte("\n"), []byte("\r\n")))
	qp.Close()
	return b.Bytes()
}

// envoyerMail remet le message au serveur c pour a, avant l'échéance de ctx.
func envoyerMail(ctx context.Context, c ConfigSMTP, a string, message []byte) error {
	if !c.configure() {
		return errSMTPAbsent
	}
	adresse := net.JoinHostPort(c.Hote, strconv.Itoa(c.Port))
	confTLS := &tls.Config{ServerName: c.Hote, RootCAs: racinesSMTP, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	if c.Securite == "tls" {
		conn, err = (&tls.Dialer{Config: confTLS}).DialContext(ctx, "tcp", adresse)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", adresse)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	if fin, ok := ctx.Deadline(); ok {
		conn.SetDeadline(fin)
	}
	cl, err := smtp.NewClient(conn, c.Hote)
	if err != nil {
		return err
	}
	defer cl.Close()
	if c.Securite == "starttls" {
		if ok, _ := cl.Extension("STARTTLS"); !ok {
			return fmt.Errorf("notifications: %s ne propose pas STARTTLS", adresse)
		}
		if err := cl.StartTLS(confTLS); err != nil {
			return err
		}
	}
	if c.Identifiant != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.Identifiant, c.MotDePasse, c.Hote)); err != nil {
			return err
		}
	}
	if err := cl.Mail(c.Expediteur); err != nil {
		return err
	}
	if err := cl.Rcpt(a); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(message); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

// TesterSMTP envoie directement, hors file, un mail de test à a, dans la
// langue de ctx ; 15 s au plus.
func TesterSMTP(ctx context.Context, d *app.Deps, a string) error {
	c, err := LireSMTP(ctx, d)
	if err != nil {
		return err
	}
	ctx, annuler := context.WithTimeout(ctx, delaiTestSMTP)
	defer annuler()
	langue := i18n.LangueDe(ctx)
	m := composerMail(c.Expediteur, a, i18n.T(langue, "notifications.test.subject"),
		i18n.T(langue, "notifications.test.text")+pied(langue, d.Cfg.URLPublique, ""), d.Cfg.URLPublique, time.Now())
	return envoyerMail(ctx, c, a, m)
}
