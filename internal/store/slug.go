package store

import (
	"strconv"
	"strings"
)

const maxSlugLen = 64

// Reserved slugs are never assigned; asking for one yields a numbered variant.
var reserved = map[string]bool{
	"api": true, "mcp": true, "healthz": true, "static": true, "login": true,
	"logout": true, "me": true, "robots.txt": true, "manage": true,
}

// Normalize turns free text into a slug: lower-case letters, digits and single dashes.
func Normalize(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxSlugLen {
		out = strings.TrimRight(out[:maxSlugLen], "-")
	}
	if out == "" {
		out = "artifact"
	}
	return out
}

// ValidSlug reports whether s is already a normalized, non-reserved slug.
func ValidSlug(s string) bool {
	return s != "" && Normalize(s) == s && !reserved[s]
}

// candidate returns base for n=1 and base-n otherwise, trimmed to the length limit.
func candidate(base string, n int) string {
	if n == 1 {
		return base
	}
	suffix := "-" + strconv.Itoa(n)
	if len(base)+len(suffix) > maxSlugLen {
		base = strings.TrimRight(base[:maxSlugLen-len(suffix)], "-")
	}
	return base + suffix
}
