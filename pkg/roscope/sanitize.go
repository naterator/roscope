package roscope

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

var (
	// WireGuard base64 32-byte public keys (43 base64 chars + '=').
	reWGKey = regexp.MustCompile(`[A-Za-z0-9+/]{43}=`)
	// ANSI CSI / OSC / C1 escape sequences.
	reANSIEscape = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
)

// Display applies configured redactions even when displaying public keys.
func (e Entry) Display(text string, showKeys bool) string {
	s := SanitizeDisplay(text)
	if e.config != nil {
		for _, redact := range e.config.spec.Redact {
			s = redact.re.ReplaceAllString(s, redact.Replacement)
		}
	}
	if !showKeys {
		s = reWGKey.ReplaceAllStringFunc(s, func(key string) string { return key[:4] + "…" + key[len(key)-4:] })
	}
	return SanitizeDisplay(s)
}

// MarshalJSON protects both raw fields, including nested context and group samples.
// Go callers can still inspect the original fields in memory.
func (e Entry) MarshalJSON() ([]byte, error) {
	type exported Entry
	e.Message = e.Display(e.Message, false)
	e.RawLine = e.Display(e.RawLine, false)
	return json.Marshal(exported(e))
}

// SanitizeDisplay strips ANSI escape sequences, neutralizes control characters
// and bidirectional overrides, and folds line breaks/tabs for safe terminal rendering.
func SanitizeDisplay(s string) string {
	if s == "" {
		return ""
	}
	cleaned := reANSIEscape.ReplaceAllString(s, "")
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case isBidiOverride(r):
			continue
		case unicode.IsControl(r):
			b.WriteString(`\x`)
			const hex = "0123456789abcdef"
			b.WriteByte(hex[(r>>4)&0xf])
			b.WriteByte(hex[r&0xf])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isBidiOverride(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C
}
