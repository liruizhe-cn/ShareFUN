package sanitize

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var ErrInvalidUsername = errors.New("invalid username")

// NormalizeUsername validates and canonicalizes a workspace username using NFKC normalization.
// Returns (displayUsername, normalizedUsername, error).
// Rejects control chars, Unicode format chars (zero-width spoofing), and whitespace inside names.
func NormalizeUsername(raw string) (display string, normalized string, err error) {
	display = strings.TrimSpace(norm.NFKC.String(raw))
	n := utf8.RuneCountInString(display)
	if n < 2 || n > 64 {
		return "", "", ErrInvalidUsername
	}
	for _, r := range display {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return "", "", ErrInvalidUsername
		}
	}
	normalized = strings.ToLower(display)
	return display, normalized, nil
}

// NormalizeUsernameLookup canonicalizes a username for login/CLI lookup without rejecting legacy whitespace names.
func NormalizeUsernameLookup(raw string) string {
	return strings.ToLower(strings.TrimSpace(norm.NFKC.String(raw)))
}
