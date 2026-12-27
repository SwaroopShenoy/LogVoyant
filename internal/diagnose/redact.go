package diagnose

import (
	"regexp"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// A value after a key: quoted (also inside escaped JSON) or a bare word.
const secretValue = `(?:\\+"[^\r\n]*?(?:\\+"|$)|"(?:\\.|[^"\\\r\n])*"?|'[^'\r\n]*'?|[^\s"']+)`

// Between a key and its value: an optional closing quote, then = : or =>.
const separator = `(?:\\*["'])?\s*(?:=>|[=:])\s*`

// Best-effort masking of common secret shapes before anything leaves the machine.
var secretRules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED KEY]"},
	{regexp.MustCompile(`([a-z][a-z0-9+.-]*://[^/\s:@]*:)[^/\s@]+@`), "${1}[REDACTED]@"},
	// The whole value, whatever the scheme.
	{regexp.MustCompile(`(?i)((?:authorization|cookie)` + separator + `(?:\\*["'])?)[^"'\\\r\n]+`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)((?:(?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|session[_-]?id)[a-z0-9_.-]*|(?:\b|_)pass\b)` + separator + `)` + secretValue), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)(bearer\s+)[a-z0-9._~+/=-]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "[REDACTED JWT]"},
	{regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), "[REDACTED AWS KEY]"},
	// GitHub, GitLab, Slack, OpenAI and Anthropic, and Google tokens.
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[abeoprs]-|sk-|AIza)[A-Za-z0-9_-]{4,}`), "[REDACTED TOKEN]"},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[REDACTED EMAIL]"},
}

// Redact masks secrets and email addresses.
func Redact(s string) string {
	for _, r := range secretRules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// A line that is only base64 is most likely part of a key or certificate.
var blobRe = regexp.MustCompile(`^\s*[A-Za-z0-9+/]{40,}={0,2}\s*$`)

// redacted returns a copy of in with secrets masked in every free-text field
// that comes from lines and events. It runs before anything is grouped or cut
// short, which would otherwise leave parts of a secret unrecognisable.
func redacted(in Input) Input {
	lines := make([]kube.Line, len(in.Lines))
	for i, l := range in.Lines {
		if blobRe.MatchString(l.Text) {
			l.Text = "[REDACTED DATA]"
		} else {
			l.Text = Redact(l.Text)
		}
		lines[i] = l
	}
	events := make([]kube.Event, len(in.Events))
	for i, e := range in.Events {
		e.Message = Redact(e.Message)
		events[i] = e
	}
	in.Lines, in.Events = lines, events
	return in
}
