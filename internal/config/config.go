// Package config reads folio's settings from FOLIO_* environment variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is the complete runtime configuration.
type Config struct {
	DataDir              string
	PrivateAddr          string
	PublicAddr           string
	PrivateBaseURL       string
	PublicBaseURL        string
	OperatorToken        string
	PublicClientIPHeader string
	MaxArtifactBytes     int64

	// Members and email.
	Dev           bool
	SMTP          SMTP
	MailLimits    MailLimits
	DefaultQuota  int64
	OperatorName  string
	OperatorEmail string
}

// SMTP is the outgoing mail server.
type SMTP struct {
	Host, User, Password, From string
	Port                       int
}

// MailLimits caps outgoing email.
type MailLimits struct {
	GlobalPerDay, LoginPerAddrHour, LoginPerAddrDay, LoginPerIPHour, SharePerSenderDay int
}

// MailEnabled reports whether SMTP is configured.
func (c Config) MailEnabled() bool { return c.SMTP.Host != "" && c.SMTP.From != "" }

// MCPEnabled reports whether the operator MCP endpoint is served.
func (c Config) MCPEnabled() bool { return c.OperatorToken != "" }

// PublicEnabled reports whether the public listener runs.
func (c Config) PublicEnabled() bool { return c.PublicAddr != "" }

const minTokenLength = 32

// Load builds a Config from getenv. Warnings describe safe-but-notable choices.
func Load(getenv func(string) string) (Config, []string, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		DataDir:              get("FOLIO_DATA_DIR", "./data"),
		PrivateAddr:          get("FOLIO_PRIVATE_ADDR", "127.0.0.1:8080"),
		PublicAddr:           get("FOLIO_PUBLIC_ADDR", ""),
		PrivateBaseURL:       strings.TrimRight(get("FOLIO_PRIVATE_BASE_URL", "http://localhost:8080"), "/"),
		PublicBaseURL:        strings.TrimRight(get("FOLIO_PUBLIC_BASE_URL", ""), "/"),
		PublicClientIPHeader: get("FOLIO_PUBLIC_CLIENT_IP_HEADER", ""),
		MaxArtifactBytes:     5 << 20,
		Dev:                  get("FOLIO_DEV", "") == "1",
		SMTP: SMTP{
			Host: get("FOLIO_SMTP_HOST", ""), User: get("FOLIO_SMTP_USER", ""), From: get("FOLIO_MAIL_FROM", ""), Port: 465,
		},
		MailLimits:    MailLimits{100, 3, 10, 10, 20},
		DefaultQuota:  200 << 20,
		OperatorName:  get("FOLIO_OPERATOR_NAME", ""),
		OperatorEmail: strings.ToLower(get("FOLIO_OPERATOR_EMAIL", "")),
	}
	var warnings []string

	ints := []struct {
		key string
		dst *int
		min int
	}{
		{"FOLIO_SMTP_PORT", &c.SMTP.Port, 1},
		{"FOLIO_MAIL_GLOBAL_PER_DAY", &c.MailLimits.GlobalPerDay, 0},
		{"FOLIO_MAIL_LOGIN_PER_ADDRESS_HOUR", &c.MailLimits.LoginPerAddrHour, 0},
		{"FOLIO_MAIL_LOGIN_PER_ADDRESS_DAY", &c.MailLimits.LoginPerAddrDay, 0},
		{"FOLIO_MAIL_LOGIN_PER_IP_HOUR", &c.MailLimits.LoginPerIPHour, 0},
		{"FOLIO_MAIL_SHARE_PER_SENDER_DAY", &c.MailLimits.SharePerSenderDay, 0},
	}
	for _, i := range ints {
		if v := get(i.key, ""); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < i.min {
				return Config{}, nil, fmt.Errorf("%s must be an integer of at least %d", i.key, i.min)
			}
			*i.dst = n
		}
	}
	if v := get("FOLIO_DEFAULT_QUOTA_BYTES", ""); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1024 {
			return Config{}, nil, errors.New("FOLIO_DEFAULT_QUOTA_BYTES must be an integer of at least 1024")
		}
		c.DefaultQuota = n
	}
	pw := getenv("FOLIO_SMTP_PASSWORD")
	if file := get("FOLIO_SMTP_PASSWORD_FILE", ""); file != "" {
		if pw != "" {
			return Config{}, nil, errors.New("set only one of FOLIO_SMTP_PASSWORD and FOLIO_SMTP_PASSWORD_FILE")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return Config{}, nil, errors.New("FOLIO_SMTP_PASSWORD_FILE is unreadable")
		}
		pw = string(b)
	}
	c.SMTP.Password = strings.TrimSpace(pw)
	if (c.SMTP.Host == "") != (c.SMTP.From == "") {
		return Config{}, nil, errors.New("set both FOLIO_SMTP_HOST and FOLIO_MAIL_FROM, or neither")
	}

	if v := get("FOLIO_MAX_ARTIFACT_BYTES", ""); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1024 {
			return Config{}, nil, errors.New("FOLIO_MAX_ARTIFACT_BYTES must be an integer of at least 1024")
		}
		c.MaxArtifactBytes = n
	}

	if err := checkBaseURL("FOLIO_PRIVATE_BASE_URL", c.PrivateBaseURL); err != nil {
		return Config{}, nil, err
	}
	if c.PublicEnabled() {
		if c.PublicBaseURL == "" {
			return Config{}, nil, errors.New("FOLIO_PUBLIC_BASE_URL is required when FOLIO_PUBLIC_ADDR is set")
		}
		if err := checkBaseURL("FOLIO_PUBLIC_BASE_URL", c.PublicBaseURL); err != nil {
			return Config{}, nil, err
		}
	}

	token := getenv("FOLIO_OPERATOR_TOKEN")
	if file := get("FOLIO_OPERATOR_TOKEN_FILE", ""); file != "" {
		if token != "" {
			return Config{}, nil, errors.New("set only one of FOLIO_OPERATOR_TOKEN and FOLIO_OPERATOR_TOKEN_FILE")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return Config{}, nil, errors.New("FOLIO_OPERATOR_TOKEN_FILE is unreadable")
		}
		token = string(b)
	}
	token = strings.TrimSpace(token)
	if token != "" && len(token) < minTokenLength {
		return Config{}, nil, fmt.Errorf("the operator token must have at least %d characters", minTokenLength)
	}
	c.OperatorToken = token
	if !c.MCPEnabled() {
		warnings = append(warnings, "no FOLIO_OPERATOR_TOKEN: create an agent token on the dashboard's Connect page to use MCP")
	}
	switch {
	case !c.PublicEnabled():
		warnings = append(warnings, "no public site: member features are disabled")
	case !c.MailEnabled() && c.Dev:
		warnings = append(warnings, "FOLIO_DEV=1 and no SMTP: sign-in and invite links are written to the log")
	case !c.MailEnabled():
		warnings = append(warnings, "no SMTP configured: member features are disabled")
	}
	return c, warnings, nil
}

func checkBaseURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("%s must be an http(s) origin such as https://folio.example.com", name)
	}
	return nil
}
