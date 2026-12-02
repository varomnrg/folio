// Package artifacts holds the operations shared by MCP tools and the dashboard: validation,
// password hashing, expiry and link building on top of the store.
package artifacts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varomnrg/folio/internal/password"
	"github.com/varomnrg/folio/internal/render"
	"github.com/varomnrg/folio/internal/store"
)

const maxExpiryDays = 3650

// Service performs artifact operations.
type Service struct {
	Store       *store.Store
	PrivateBase string
	PublicBase  string // empty when no public listener
	MaxBytes    int64
	Now         func() time.Time
	WriteLimits *Limiter // shared by the API and MCP; nil means unlimited
}

// Info is an artifact's metadata as returned to agents and the dashboard.
type Info struct {
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	Version      int    `json:"version"`
	URL          string `json:"url"`
	PublicURL    string `json:"public_url,omitempty"`
	Public       bool   `json:"public"`
	HasPassword  bool   `json:"has_password"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Expired      bool   `json:"expired,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	UpdatedAt    string `json:"updated_at"`
	Owner        string `json:"owner,omitempty"` // member handle; empty for the operator
	Locked       bool   `json:"locked_private,omitempty"`
	ShareHistory bool   `json:"share_history,omitempty"`
	Description  string `json:"description,omitempty"`
	Format       string `json:"format"`  // "html" or "markdown"
	Starred      bool   `json:"starred"` // by the caller; filled by the caller's surface
}

// InfoOf converts store metadata to Info.
func (s *Service) InfoOf(a store.Artifact) Info {
	i := Info{
		Slug: a.Slug, Title: a.Title, Version: a.CurrentVer, Public: a.Public,
		HasPassword: a.HasPassword(), SizeBytes: a.SizeBytes,
		URL:       s.PrivateBase + "/a/" + a.Slug + "/",
		UpdatedAt: a.UpdatedAt.UTC().Format(time.RFC3339),
		Expired:   a.Expired(s.Now()),
		Owner:     a.OwnerHandle, Locked: a.OperatorLocked, ShareHistory: a.ShareHistory,
		Description: a.Description, Format: a.Format,
	}
	if i.Format == "" {
		i.Format = store.FormatHTML
	}
	if a.Public && s.PublicBase != "" {
		i.PublicURL = s.PublicBase + "/a/" + a.Slug + "/"
	}
	if !a.ExpiresAt.IsZero() {
		i.ExpiresAt = a.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return i
}

func (s *Service) checkHTML(html string) error { return s.checkBody("html", html) }

func (s *Service) checkBody(name, body string) error {
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("%s is empty", name)
	}
	if int64(len(body)) > s.MaxBytes {
		return fmt.Errorf("%s is %d bytes; the limit is %d", name, len(body), s.MaxBytes)
	}
	if !utf8.ValidString(body) {
		return fmt.Errorf("%s must be UTF-8 text", name)
	}
	return nil
}

// body picks the content of a publish or update: exactly one of html and markdown. It returns the
// stored bytes and format; ok is false when neither is given.
func (s *Service) body(html, markdown *string) (data []byte, format string, ok bool, err error) {
	switch {
	case html != nil && markdown != nil:
		return nil, "", false, errors.New("give html or markdown, not both")
	case markdown != nil:
		if err := s.checkBody("markdown", *markdown); err != nil {
			return nil, "", false, err
		}
		return []byte(*markdown), store.FormatMarkdown, true, nil
	case html != nil:
		if err := s.checkHTML(*html); err != nil {
			return nil, "", false, err
		}
		return []byte(*html), store.FormatHTML, true, nil
	}
	return nil, "", false, nil
}

// Document returns version n (0: current) of slug as a servable HTML document: stored HTML as-is,
// Markdown rendered. source is the stored body, format its format.
func (s *Service) Document(ctx context.Context, a store.Artifact, n int) (doc, source []byte, format string, shown int, err error) {
	b, err := s.Store.Body(ctx, a.Slug, n)
	if err != nil {
		return nil, nil, "", 0, err
	}
	if b.Format == store.FormatMarkdown {
		return render.Document(a.Title, b.Data), b.Data, b.Format, b.N, nil
	}
	return b.Data, b.Data, store.FormatHTML, b.N, nil
}

func (s *Service) expiry(days int) (time.Time, error) {
	if days < 0 || days > maxExpiryDays {
		return time.Time{}, fmt.Errorf("expires_in_days must be between 0 and %d", maxExpiryDays)
	}
	if days == 0 {
		return time.Time{}, nil
	}
	return s.Now().Add(time.Duration(days) * 24 * time.Hour), nil
}

func checkTitle(t string) (string, error) {
	t = strings.TrimSpace(t)
	if t == "" {
		return "", errors.New("title is required")
	}
	if utf8.RuneCountInString(t) > 200 {
		return "", errors.New("title must be at most 200 characters")
	}
	return t, nil
}

const maxDescription = 300

func checkDescription(d string) (string, error) {
	d = strings.TrimSpace(d)
	if utf8.RuneCountInString(d) > maxDescription {
		return "", fmt.Errorf("description must be at most %d characters", maxDescription)
	}
	return d, nil
}

// PublishInput creates an artifact.
type PublishInput struct {
	Title         string // optional for Markdown: defaults to the first # heading
	HTML          string
	Markdown      string // instead of HTML
	Slug          string
	Public        bool
	Password      string
	ExpiresInDays int
	Description   string
}

// Publish creates a new operator artifact and returns its info.
func (s *Service) Publish(ctx context.Context, in PublishInput) (Info, error) {
	return s.publish(ctx, in, 0, 0)
}

func (s *Service) publish(ctx context.Context, in PublishInput, owner, quota int64) (Info, error) {
	var htmlIn, mdIn *string
	if in.Markdown != "" {
		mdIn = &in.Markdown
	}
	if in.HTML != "" || mdIn == nil {
		htmlIn = &in.HTML
	}
	data, format, _, err := s.body(htmlIn, mdIn)
	if err != nil {
		return Info{}, err
	}
	if strings.TrimSpace(in.Title) == "" && format == store.FormatMarkdown {
		in.Title = render.Title(data)
	}
	title, err := checkTitle(in.Title)
	if err != nil {
		return Info{}, err
	}
	exp, err := s.expiry(in.ExpiresInDays)
	if err != nil {
		return Info{}, err
	}
	desc, err := checkDescription(in.Description)
	if err != nil {
		return Info{}, err
	}
	var hash string
	if in.Password != "" {
		if hash, err = password.Hash(in.Password); err != nil {
			return Info{}, err
		}
	}
	a, err := s.Store.Create(ctx, store.CreateInput{
		Title: title, HTML: data, Format: format, Slug: in.Slug, Public: in.Public,
		PasswordHash: hash, ExpiresAt: exp, OwnerID: owner, QuotaBytes: quota, Description: desc,
	})
	if err != nil {
		return Info{}, err
	}
	return s.InfoOf(a), nil
}

// UpdateInput changes an artifact; nil fields are unchanged.
type UpdateInput struct {
	HTML          *string
	Markdown      *string // instead of HTML
	Title         *string
	Public        *bool
	Password      *string // "" clears
	ExpiresInDays *int    // 0 clears
	ShareHistory  *bool
	Description   *string // "" clears
	quota         int64
}

// Update applies in and returns the new info.
func (s *Service) Update(ctx context.Context, slug string, in UpdateInput) (Info, error) {
	var u store.UpdateInput
	data, format, ok, err := s.body(in.HTML, in.Markdown)
	if err != nil {
		return Info{}, err
	}
	if ok {
		u.HTML, u.Format = data, format
	}
	if in.Title != nil {
		t, err := checkTitle(*in.Title)
		if err != nil {
			return Info{}, err
		}
		u.Title = &t
	}
	u.Public = in.Public
	u.ShareHistory = in.ShareHistory
	if in.Description != nil {
		d, err := checkDescription(*in.Description)
		if err != nil {
			return Info{}, err
		}
		u.Description = &d
	}
	u.QuotaBytes = in.quota
	if in.Password != nil {
		hash := ""
		if *in.Password != "" {
			var err error
			if hash, err = password.Hash(*in.Password); err != nil {
				return Info{}, err
			}
		}
		u.PasswordHash = &hash
	}
	if in.ExpiresInDays != nil {
		exp, err := s.expiry(*in.ExpiresInDays)
		if err != nil {
			return Info{}, err
		}
		u.ExpiresAt = &exp
	}
	a, err := s.Store.Update(ctx, slug, u)
	if err != nil {
		return Info{}, err
	}
	return s.InfoOf(a), nil
}
