// Package mail sends email over SMTP and enforces persistent send limits.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Config holds SMTP settings.
type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	Dev      bool
}

// Enabled reports whether real SMTP delivery is configured.
func (c Config) Enabled() bool { return c.Host != "" && c.From != "" }

// DevOnly reports whether mail should only be logged.
func (c Config) DevOnly() bool { return !c.Enabled() && c.Dev }

// Message is an outgoing email.
type Message struct {
	To, Subject, Text, HTML string
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// LogSender logs messages instead of sending them (dev only).
type LogSender struct{ Log *slog.Logger }

func (l LogSender) Send(ctx context.Context, m Message) error {
	log := l.Log
	if log == nil {
		log = slog.Default()
	}
	log.InfoContext(ctx, "dev mail", "to", m.To, "subject", m.Subject, "text", m.Text)
	return nil
}

// SMTPSender sends over implicit TLS with AUTH PLAIN.
type SMTPSender struct {
	Config    Config
	TLSConfig *tls.Config // optional; for tests
	Timeout   time.Duration
}

const sendTimeout = 20 * time.Second

func checkHeader(name, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("mail: invalid %s header", name)
	}
	return nil
}

func addrOnly(s string) (string, error) {
	a, err := mailAddr(s)
	if err != nil {
		return "", err
	}
	return a, nil
}

func mailAddr(s string) (string, error) {
	if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\r\n<>\x00") {
		return "", errors.New("mail: invalid address")
	}
	return s, nil
}

func domainOf(from string) string {
	if i := strings.LastIndex(from, "@"); i >= 0 {
		return strings.TrimRight(from[i+1:], "> ")
	}
	return "localhost"
}

// build renders the RFC 5322 message.
func build(from string, m Message, now time.Time) ([]byte, error) {
	for n, v := range map[string]string{"From": from, "To": m.To, "Subject": m.Subject} {
		if err := checkHeader(n, v); err != nil {
			return nil, err
		}
	}
	var id [12]byte
	_, _ = rand.Read(id[:])
	var b bytes.Buffer
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", from)
	h("To", m.To)
	h("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+domainOf(from)+">")
	h("MIME-Version", "1.0")
	if m.HTML == "" {
		h("Content-Type", "text/plain; charset=utf-8")
		h("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		qp(&b, m.Text)
		return b.Bytes(), nil
	}
	mw := multipart.NewWriter(&b)
	h("Content-Type", "multipart/alternative; boundary="+mw.Boundary())
	b.WriteString("\r\n")
	for _, p := range []struct{ typ, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {p.typ + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		qp(pw, p.body)
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func qp(w interface{ Write([]byte) (int, error) }, s string) {
	q := quotedprintable.NewWriter(w)
	_, _ = q.Write([]byte(s))
	_ = q.Close()
}

func (s SMTPSender) Send(ctx context.Context, m Message) error {
	c := s.Config
	if !c.Enabled() {
		return errors.New("mail: SMTP not configured")
	}
	from, err := addrOnly(c.From)
	if err != nil {
		return err
	}
	to, err := mailAddr(m.To)
	if err != nil {
		return err
	}
	body, err := build(from, Message{To: to, Subject: m.Subject, Text: m.Text, HTML: m.HTML}, time.Now())
	if err != nil {
		return err
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = sendTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()

	cfg := &tls.Config{}
	if s.TLSConfig != nil {
		cfg = s.TLSConfig.Clone()
	}
	cfg.ServerName = c.Host
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	port := c.Port
	if port == 0 {
		port = 465
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Deadline: deadline}, Config: cfg}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("mail: dial: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return fmt.Errorf("mail: smtp: %w", err)
	}
	defer cl.Close()
	if c.User != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := cl.Mail(from); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := cl.Rcpt(to); err != nil {
		return fmt.Errorf("mail: rcpt: %w", err)
	}
	w, err := cl.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("mail: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: send: %w", err)
	}
	return cl.Quit()
}
