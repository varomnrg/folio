// Command folio serves self-hosted artifacts for AI agents.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/varomnrg/folio/internal/api"
	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/cli"
	"github.com/varomnrg/folio/internal/config"
	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
	"github.com/varomnrg/folio/internal/web"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] != "serve" {
		os.Exit(cli.Run(os.Args[1:], version, os.Stdin, os.Stdout, os.Stderr, os.Getenv))
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("folio stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, warnings, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		log.Warn(w)
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := &artifacts.Service{Store: st, PrivateBase: cfg.PrivateBaseURL, MaxBytes: cfg.MaxArtifactBytes, Now: time.Now, WriteLimits: artifacts.NewWriteLimiter()}
	if cfg.PublicEnabled() {
		svc.PublicBase = cfg.PublicBaseURL
	}
	acc := &members.Accounts{
		Store: st, Svc: svc, PublicBase: svc.PublicBase, PrivateBase: cfg.PrivateBaseURL,
		OperatorName: cfg.OperatorName, OperatorEmail: cfg.OperatorEmail, DefaultQuota: cfg.DefaultQuota, Log: log,
		Limiter: &mail.Limiter{DB: st.DB(), Limits: mail.Limits(cfg.MailLimits)},
	}
	switch {
	case cfg.MailEnabled():
		acc.Mail = mail.SMTPSender{Config: mail.Config{Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, User: cfg.SMTP.User, Password: cfg.SMTP.Password, From: cfg.SMTP.From}}
	case cfg.Dev:
		acc.Mail = mail.LogSender{Log: log}
	}
	mcpserver.Version = version
	// Room for a maximum-size artifact JSON-escaped plus the envelope.
	maxBody := cfg.MaxArtifactBytes*2 + 64<<10
	// The private MCP and API always exist: they admit FOLIO_OPERATOR_TOKEN (when set) and tokens
	// created on the dashboard's Connect page.
	mcpHandler := mcpserver.Handler(svc, acc, cfg.OperatorToken, maxBody)
	var memberMCP http.Handler
	if acc.Enabled() {
		memberMCP = mcpserver.MemberHandler(svc, acc, maxBody)
	}
	privateAPI := api.Private(svc, acc, cfg.OperatorToken, maxBody)
	var memberAPI http.Handler
	if acc.Enabled() {
		memberAPI = api.Public(svc, acc, maxBody)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, err := web.NewApp(ctx, svc, acc, mcpHandler, memberMCP, cfg.PublicClientIPHeader, log)
	if err != nil {
		return err
	}

	app.API, app.MemberAPI = privateAPI, memberAPI
	servers := []*http.Server{newServer(cfg.PrivateAddr, app.PrivateHandler(cfg.PrivateBaseURL))}
	if cfg.PublicEnabled() {
		servers = append(servers, newServer(cfg.PublicAddr, app.PublicHandler(cfg.PublicBaseURL)))
	}
	errs := make(chan error, len(servers))
	for _, s := range servers {
		log.Info("listening", "addr", s.Addr)
		go func(s *http.Server) {
			if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- err
			}
		}(s)
	}

	go sweep(ctx, st, log)
	counter := stats.For(st)
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := counter.Flush(context.Background()); err != nil {
					log.Error("view count flush", "err", err)
				}
			}
		}
	}()

	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	stop()
	<-flushed
	if ferr := counter.Flush(shutdown); ferr != nil {
		log.Error("view count flush", "err", ferr)
	}
	return err
}

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr: addr, Handler: h,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second,
		WriteTimeout: 120 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 64 << 10,
	}
}

// sweep deletes artifacts more than seven days past their expiry, hourly.
func sweep(ctx context.Context, st *store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := st.SweepExpired(ctx, 7*24*time.Hour); err != nil {
			log.Error("expiry sweep", "err", err)
		} else if n > 0 {
			log.Info("expiry sweep", "deleted", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
