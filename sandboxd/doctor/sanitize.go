package doctor

import (
	"regexp"
	"strings"
)

const (
	maxEvidenceRunes = 240
	maxSampleRunes   = 80
	maxSamples       = 32
)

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

// sanitizeText strips sensitive plaintext patterns, control characters and
// bounds length. Evidence and sample summaries always pass through this.
func sanitizeText(s string, maxRunes int) string {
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
		if maxRunes > 0 && count >= maxRunes {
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

// sanitizeSamples bounds count and sanitizes every string field.
func sanitizeSamples(in []SampleSummary) []SampleSummary {
	if len(in) == 0 {
		return nil
	}
	n := len(in)
	if n > maxSamples {
		n = maxSamples
	}
	out := make([]SampleSummary, 0, n)
	for _, s := range in[:n] {
		if s.Count < 0 {
			s.Count = 0
		}
		s.Name = sanitizeText(s.Name, maxSampleRunes)
		if s.Name == "" {
			s.Name = "sample"
		}
		s.Expected = sanitizeText(s.Expected, maxSampleRunes)
		s.Observed = sanitizeText(s.Observed, maxSampleRunes)
		out = append(out, s)
	}
	return out
}

func sanitizePortWarnings(in []PortWarning) []PortWarning {
	if len(in) == 0 {
		return nil
	}
	out := make([]PortWarning, 0, len(in))
	for _, w := range in {
		w.Message = sanitizeText(w.Message, 200)
		w.Suggestion = sanitizeText(w.Suggestion, 200)
		w.Listener = sanitizeText(w.Listener, maxSampleRunes)
		w.Kind = sanitizeText(w.Kind, maxSampleRunes)
		w.Address = sanitizeText(w.Address, maxSampleRunes)
		out = append(out, w)
	}
	return out
}
