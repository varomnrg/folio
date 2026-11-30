package mail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE email_events (kind TEXT NOT NULL, key TEXT NOT NULL, at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestLimiter(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	l := &Limiter{DB: testDB(t), Limits: Limits{GlobalPerDay: 5}, Now: func() time.Time { return now }}
	chk := Check{Key: "a@x", Max: 2, Window: time.Hour}
	for i := 0; i < 2; i++ {
		if ok, err := l.Allow(ctx, "login", chk); err != nil || !ok {
			t.Fatalf("allow %d: %v %v", i, ok, err)
		}
	}
	if ok, _ := l.Allow(ctx, "login", chk); ok {
		t.Fatal("third should be denied")
	}
	if n, _ := l.Count(ctx, "login", "a@x", time.Hour); n != 2 {
		t.Fatalf("count %d", n)
	}
	now = now.Add(61 * time.Minute)
	if ok, _ := l.Allow(ctx, "login", chk); !ok {
		t.Fatal("window should have passed")
	}
	// Record does not count globally.
	for i := 0; i < 10; i++ {
		if err := l.Record(ctx, "login-ip", "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	if ex, _ := l.GlobalExhausted(ctx); ex {
		t.Fatal("not exhausted")
	}
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow(ctx, "share", Check{Key: "u", Max: 9, Window: time.Hour}); !ok {
			t.Fatal("share denied early")
		}
	}
	if ex, _ := l.GlobalExhausted(ctx); !ex {
		t.Fatal("should be exhausted")
	}
	if ok, _ := l.Allow(ctx, "share", Check{Key: "u", Max: 9, Window: time.Hour}); ok {
		t.Fatal("global should deny")
	}
	// UTC day rollover.
	now = time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
	if ex, _ := l.GlobalExhausted(ctx); ex {
		t.Fatal("new day should reset")
	}
	if ok, _ := l.Allow(ctx, "share", Check{Key: "u", Max: 9, Window: time.Hour}); !ok {
		t.Fatal("new day should allow")
	}
	// Pruning: rows older than 2 days are removed.
	now = now.Add(72 * time.Hour)
	if ok, _ := l.Allow(ctx, "share", Check{Key: "u", Max: 9, Window: time.Hour}); !ok {
		t.Fatal(ok)
	}
	var n int
	_ = l.DB.QueryRow(`SELECT COUNT(*) FROM email_events WHERE at < ?`, now.Add(-48*time.Hour).Unix()).Scan(&n)
	if n != 0 {
		t.Fatalf("not pruned: %d", n)
	}
}

func TestDefaultsConfig(t *testing.T) {
	if d := Defaults(); d != (Limits{100, 3, 10, 10, 20}) {
		t.Fatal(d)
	}
	if !(Config{Host: "h", From: "f"}).Enabled() || (Config{Host: "h"}).Enabled() {
		t.Fatal("enabled")
	}
	if !(Config{Dev: true}).DevOnly() || (Config{Host: "h", From: "f", Dev: true}).DevOnly() {
		t.Fatal("devonly")
	}
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

type captured struct {
	auth, from, rcpt, data string
}

func fakeServer(t *testing.T) (port int, pool *x509.CertPool, got chan captured) {
	t.Helper()
	cert := selfSigned(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	pool = x509.NewCertPool()
	c, _ := x509.ParseCertificate(cert.Certificate[0])
	pool.AddCert(c)
	got = make(chan captured, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := func(s string) { conn.Write([]byte(s + "\r\n")) }
		var cp captured
		w("220 fake ESMTP")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "EHLO"):
				w("250-fake\r\n250 AUTH PLAIN")
			case strings.HasPrefix(up, "AUTH PLAIN"):
				cp.auth = strings.TrimSpace(line[len("AUTH PLAIN"):])
				w("235 ok")
			case strings.HasPrefix(up, "MAIL FROM:"):
				cp.from = line[len("MAIL FROM:"):]
				w("250 ok")
			case strings.HasPrefix(up, "RCPT TO:"):
				cp.rcpt = line[len("RCPT TO:"):]
				w("250 ok")
			case up == "DATA":
				w("354 go")
				var sb strings.Builder
				for {
					l, _ := r.ReadString('\n')
					if l == ".\r\n" {
						break
					}
					sb.WriteString(l)
				}
				cp.data = sb.String()
				w("250 queued")
			case up == "QUIT":
				w("221 bye")
				got <- cp
				return
			default:
				w("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, pool, got
}

func TestSMTPSender(t *testing.T) {
	port, pool, got := fakeServer(t)
	s := SMTPSender{
		Config:    Config{Host: "127.0.0.1", Port: port, User: "u", Password: "p", From: "noreply@example.org"},
		TLSConfig: &tls.Config{RootCAs: pool},
	}
	err := s.Send(context.Background(), Message{To: "a@b.example", Subject: "Héllo", Text: "plain é", HTML: "<p>hi</p>"})
	if err != nil {
		t.Fatal(err)
	}
	cp := <-got
	raw, _ := base64.StdEncoding.DecodeString(cp.auth)
	if string(raw) != "\x00u\x00p" {
		t.Fatalf("auth %q", raw)
	}
	if !strings.Contains(cp.from, "noreply@example.org") || !strings.Contains(cp.rcpt, "a@b.example") {
		t.Fatalf("envelope %+v", cp)
	}
	for _, want := range []string{
		"From: noreply@example.org\r\n", "To: a@b.example\r\n", "Subject: =?utf-8?q?H=C3=A9llo?=\r\n",
		"Date: ", "MIME-Version: 1.0\r\n", "multipart/alternative; boundary=",
		"Content-Transfer-Encoding: quoted-printable", "text/html; charset=utf-8", "plain =C3=A9",
	} {
		if !strings.Contains(cp.data, want) {
			t.Errorf("missing %q in\n%s", want, cp.data)
		}
	}
	if !strings.Contains(cp.data, "Message-ID: <") || !strings.Contains(cp.data, "@example.org>") {
		t.Errorf("message-id: %s", cp.data)
	}
}

func TestHeaderInjection(t *testing.T) {
	s := SMTPSender{Config: Config{Host: "127.0.0.1", Port: 1, From: "f@example.org"}}
	for _, m := range []Message{
		{To: "a@b\r\nBcc: x@y", Subject: "s"},
		{To: "a@b", Subject: "s\r\nBcc: x@y"},
		{To: "a@b\n", Subject: "s"},
	} {
		err := s.Send(context.Background(), m)
		if err == nil || strings.Contains(err.Error(), "dial") {
			t.Errorf("%+v: want rejection, got %v", m, err)
		}
	}
	s.Config.From = "f@example.org\r\nBcc: x"
	if err := s.Send(context.Background(), Message{To: "a@b", Subject: "s"}); err == nil || strings.Contains(err.Error(), "dial") {
		t.Errorf("from: %v", err)
	}
}
