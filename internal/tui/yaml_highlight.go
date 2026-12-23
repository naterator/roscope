//go:build !plan9

package tui

import (
	"strconv"
	"strings"
	"unicode"
)

// highlightYAMLLine applies subtle, theme-aware YAML syntax highlighting to a
// single sanitized line while preserving every character verbatim so
// ansi.Strip(highlightYAMLLine(line, t)) == line. In NoColor mode it returns
// the line untouched.
func highlightYAMLLine(line string, t Theme) string {
	if t.NoColor || line == "" {
		return line
	}
	trimmedLeft := strings.TrimLeft(line, " \t")
	indentLen := len(line) - len(trimmedLeft)
	indent := line[:indentLen]
	if trimmedLeft == "" {
		return line
	}
	if strings.HasPrefix(trimmedLeft, "#") {
		return indent + t.Muted.Render(trimmedLeft)
	}
	if strings.HasPrefix(trimmedLeft, "---") || strings.HasPrefix(trimmedLeft, "...") {
		rest := trimmedLeft[3:]
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
			return indent + t.Muted.Render(trimmedLeft)
		}
	}

	var b strings.Builder
	b.WriteString(indent)
	rest := trimmedLeft

	// Leading YAML sequence item dash ("- " or bare "-").
	if rest == "-" {
		b.WriteString(t.KeyHint.Render("-"))
		return b.String()
	}
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "-\t") {
		b.WriteString(t.KeyHint.Render("-"))
		wsEnd := 1
		for wsEnd < len(rest) && (rest[wsEnd] == ' ' || rest[wsEnd] == '\t') {
			wsEnd++
		}
		b.WriteString(rest[1:wsEnd])
		rest = rest[wsEnd:]
		if rest == "" {
			return b.String()
		}
		if strings.HasPrefix(rest, "#") {
			b.WriteString(t.Muted.Render(rest))
			return b.String()
		}
	}

	// Block mapping key ("key:" or "key: value") when not starting a flow value.
	if keyIdx := findYAMLMappingColon(rest); keyIdx > 0 {
		key := rest[:keyIdx]
		b.WriteString(highlightYAMLKey(key, t))
		b.WriteString(t.Muted.Render(":"))
		after := rest[keyIdx+1:]
		if after != "" {
			b.WriteString(highlightYAMLValue(after, t))
		}
		return b.String()
	}

	b.WriteString(highlightYAMLValue(rest, t))
	return b.String()
}

// findYAMLMappingColon returns the index of the mapping key delimiter ':' in s
// when s begins with a YAML mapping key, or -1 otherwise.
func findYAMLMappingColon(s string) int {
	if s == "" {
		return -1
	}
	if s[0] == '{' || s[0] == '[' || s[0] == '#' || s[0] == '\'' || s[0] == '"' {
		return -1
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ':', '\'', '"', '{', '}', '[', ']':
			if s[i] != ':' {
				return -1
			}
			if i == len(s)-1 || s[i+1] == ' ' || s[i+1] == '\t' {
				return i
			}
		}
	}
	return -1
}

func highlightYAMLKey(key string, t Theme) string {
	trimmed := strings.TrimRight(key, " \t")
	trail := key[len(trimmed):]
	return t.Charts.RX.Render(trimmed) + trail
}

// highlightYAMLValue highlights scalars, quoted strings, flow maps/lists
// ({key: val}, [a, b]), and trailing comments while preserving whitespace.
func highlightYAMLValue(s string, t Theme) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		ch := s[i]
		// Preserve whitespace verbatim.
		if ch == ' ' || ch == '\t' {
			start := i
			for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
			b.WriteString(s[start:i])
			continue
		}
		// Comment outside quotes when at start or preceded by whitespace.
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			b.WriteString(t.Muted.Render(s[i:]))
			break
		}
		// Single-quoted YAML string ('' escapes a literal single quote).
		if ch == '\'' {
			start := i
			i++
			for i < len(s) {
				if s[i] == '\'' {
					if i+1 < len(s) && s[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			b.WriteString(t.OKText.Render(s[start:i]))
			continue
		}
		// Double-quoted YAML string (\" escapes a literal quote).
		if ch == '"' {
			start := i
			i++
			for i < len(s) {
				if s[i] == '\\' && i+1 < len(s) {
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				i++
			}
			b.WriteString(t.OKText.Render(s[start:i]))
			continue
		}
		// Flow punctuation.
		if ch == '{' || ch == '}' || ch == '[' || ch == ']' || ch == ',' {
			b.WriteString(t.Muted.Render(s[i : i+1]))
			i++
			continue
		}
		// Bare token up to flow delimiter, quote, or inline comment.
		start := i
		colonPos := -1
		for i < len(s) {
			c := s[i]
			if c == '{' || c == '}' || c == '[' || c == ']' || c == ',' {
				break
			}
			if c == '#' && i > start && (s[i-1] == ' ' || s[i-1] == '\t') {
				break
			}
			if c == ':' && colonPos < 0 && i > start && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				colonPos = i
				i++
				break
			}
			i++
		}
		if colonPos > start {
			b.WriteString(highlightYAMLKey(s[start:colonPos], t))
			b.WriteString(t.Muted.Render(":"))
			continue
		}
		token := s[start:i]
		b.WriteString(highlightYAMLScalar(token, t))
	}
	return b.String()
}

func highlightYAMLScalar(token string, t Theme) string {
	trimmed := strings.TrimRight(token, " \t")
	trail := token[len(trimmed):]
	if trimmed == "" {
		return token
	}
	switch strings.ToLower(trimmed) {
	case "true", "false", "null", "~", "yes", "no", "on", "off":
		return t.Charts.WG.Render(trimmed) + trail
	}
	if isYAMLNumberOrDuration(trimmed) {
		return t.WarnText.Render(trimmed) + trail
	}
	return t.NormalText.Render(trimmed) + trail
}

func isYAMLNumberOrDuration(s string) bool {
	if s == "" {
		return false
	}
	if _, err := strconv.ParseInt(s, 0, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	// Go-style durations such as 5s, 2m, 500ms, 24h, 1h30m.
	hasDigit := false
	i := 0
	for i < len(s) {
		start := i
		for i < len(s) && unicode.IsDigit(rune(s[i])) {
			i++
		}
		if i == start {
			return false
		}
		hasDigit = true
		unitStart := i
		for i < len(s) && unicode.IsLetter(rune(s[i])) {
			i++
		}
		switch s[unitStart:i] {
		case "ns", "us", "ms", "s", "m", "h", "d":
		default:
			return false
		}
	}
	return hasDigit
}
