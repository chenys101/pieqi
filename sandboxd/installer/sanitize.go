package installer

import (
	"regexp"
	"strings"
)

const maxAuditDetailRunes = 240

var redactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`), `${1} [REDACTED]`},
	{regexp.MustCompile(`(?i)\b(PIEQI_[A-Z0-9_]+)\s*[=:]\s*[^\s,;]+`), `${1}=[REDACTED]`},
	{regexp.MustCompile(`(?i)\b(token|secret|password|passwd|credential|api[_-]?key|authorization|cookie)\s*[=:]\s*[^\s,;]+`), `${1}=[REDACTED]`},
	{regexp.MustCompile(`\bghp_[A-Za-z0-9]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{8,}\b`), `[REDACTED]`},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`), `[REDACTED]`},
	{regexp.MustCompile(`(?i)\b[A-Za-z]:\\Users\\[^\\\s]+`), `%USERPROFILE%`},
	{regexp.MustCompile(`(?i)(/home/|/Users/)[^/\s]+`), `~`},
}

// SanitizeText redacts credential-like values and user home prefixes from
// installer audit/log detail and bounds its length.
func SanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	for _, r := range redactors {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	var b strings.Builder
	lastSpace := false
	count := 0
	truncated := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		if r == ' ' {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		if count >= maxAuditDetailRunes {
			truncated = true
			break
		}
		b.WriteRune(r)
		count++
	}
	out := strings.TrimSpace(b.String())
	if truncated {
		out += "..."
	}
	return out
}
