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
}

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
	}
	var warnings []string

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
		warnings = append(warnings, "no operator token configured: MCP is disabled")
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
