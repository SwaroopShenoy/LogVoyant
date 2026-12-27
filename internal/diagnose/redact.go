package diagnose

import (
	"regexp"
	"strings"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// A value after a key: quoted (also inside escaped JSON) or a bare word.
const secretValue = `(?:\\+"[^\r\n]*?(?:\\+"|$)|"(?:\\.|[^"\\\r\n])*"?|'[^'\r\n]*'?|[^\s"']+)`

// Between a key and its value: an optional closing quote, then = : or =>.
const separator = `(?:\\*["'])?\s*(?:=>|[=:])\s*`

const secretKeys = `password|passwd|passphrase|pwd|secret|token|api[_-]?key|access[_-]?key|account[_-]?key|private[_-]?key|credential|session[_-]?id`

type secretRule struct {
	// hints are lower-case strings, one of which any match contains. They save
	// running the expression on most lines.
	hints []string
	re    *regexp.Regexp
	repl  string
}

var keyHints = []string{"pass", "pwd", "secret", "token", "key", "credential", "session"}

// Best-effort masking of common secret shapes before anything leaves the machine.
var secretRules = []secretRule{
	{[]string{"private key"}, regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED KEY]"},
	// The password may itself contain @.
	{[]string{"://"}, regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^/\s:@]*:)[^/\s]+@`), "${1}[REDACTED]@"},
	// Go MySQL: user:password@tcp(host)
	{[]string{"@tcp(", "@udp(", "@unix("}, regexp.MustCompile(`([A-Za-z0-9._-]+:)[^\s/]+(@(?:tcp|udp|unix)\()`), "${1}[REDACTED]${2}"},
	// A list or object under a secret key goes as a whole.
	{append([]string{"authorization", "cookie"}, keyHints...), regexp.MustCompile(`(?i)((?:authorization|cookie|(?:` + secretKeys + `)[a-z0-9_.-]*)` + separator + `)(?:\[[^\]\r\n]*\]?|\{[^{}\r\n]*\}?)`), "${1}[REDACTED]"},
	// Environment variables as Kubernetes writes them.
	{keyHints, regexp.MustCompile(`(?i)(\\*"name\\*"\s*:\s*\\*"[a-z0-9_.-]*(?:` + secretKeys + `|pass)[a-z0-9_.-]*\\*"\s*,\s*\\*"value\\*"\s*:\s*)` + secretValue), "${1}[REDACTED]"},
	// The whole value, whatever the scheme.
	{[]string{"authorization", "cookie"}, regexp.MustCompile(`(?i)((?:authorization|cookie)` + separator + `(?:\\*["'])?)[^"'\\\r\n]+`), "${1}[REDACTED]"},
	{keyHints, regexp.MustCompile(`(?i)((?:(?:` + secretKeys + `)[a-z0-9_.-]*|(?:\b|_)pass\b)` + separator + `)` + secretValue), "${1}[REDACTED]"},
	// Command line flags: --password x
	{keyHints, regexp.MustCompile(`(?i)(--?(?:` + secretKeys + `)[a-z0-9_-]*\s+)` + secretValue), "${1}[REDACTED]"},
	// Signed URLs.
	{[]string{"sig", "x-amz-", "x-goog-"}, regexp.MustCompile(`(?i)([?&](?:sig|signature|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature)=)[^&\s"']+`), "${1}[REDACTED]"},
	{[]string{"hooks.slack.com"}, regexp.MustCompile(`(hooks\.slack\.com/services/)[A-Za-z0-9/_-]+`), "${1}[REDACTED]"},
	{[]string{"bearer"}, regexp.MustCompile(`(?i)(bearer\s+)[a-z0-9._~+/=-]{8,}`), "${1}[REDACTED]"},
	{[]string{"eyj"}, regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "[REDACTED JWT]"},
	{[]string{"akia", "asia"}, regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), "[REDACTED AWS KEY]"},
	// GitHub, GitLab, Slack, OpenAI, Anthropic, Google, Stripe, npm and Hugging Face.
	{[]string{"gh", "github_pat_", "glpat-", "xox", "sk-", "aiza", "_live_", "_test_", "npm_", "hf_"},
		regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[abeoprs]-|sk-|AIza|(?:sk|rk|pk)_(?:live|test)_|npm_|hf_)[A-Za-z0-9_-]{4,}`), "[REDACTED TOKEN]"},
	{[]string{"@"}, regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[REDACTED EMAIL]"},
}

// Redact masks secrets and email addresses.
func Redact(s string) string {
	lower := strings.ToLower(s)
	for _, r := range secretRules {
		for _, hint := range r.hints {
			if strings.Contains(lower, hint) {
				s = r.re.ReplaceAllString(s, r.repl)
				break
			}
		}
	}
	return s
}

var (
	// A line that is only base64 is most likely part of a key or certificate.
	blobRe     = regexp.MustCompile(`^\s*[A-Za-z0-9+/]{40,}={0,2}\s*$`)
	base64Run  = regexp.MustCompile(`[A-Za-z0-9+/]{40,}={0,2}`)
	keyBeginRe = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	keyEndRe   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
)

const (
	// Far more than the prompt shows of a line, and it bounds the work.
	maxRedactBytes = 1000
	maxKeyLines    = 100
)

// redactLines masks each line, following private keys that are spread over the
// lines of one container, whatever each line is prefixed with.
func redactLines(in []kube.Line) []kube.Line {
	lines := make([]kube.Line, len(in))
	inKey := map[string]int{}  // lines left to mask, by container
	seen := map[string][]int{} // earlier lines, by container
	for i, l := range in {
		if len(l.Text) > maxRedactBytes {
			l.Text = l.Text[:maxRedactBytes]
		}
		source := l.Pod + "/" + l.Container
		begins, ends := keyBeginRe.MatchString(l.Text), keyEndRe.MatchString(l.Text)
		switch {
		case inKey[source] > 0 && !begins:
			inKey[source]--
			if ends {
				inKey[source] = 0
			}
			l.Text = "[REDACTED KEY]"
		case blobRe.MatchString(l.Text):
			l.Text = "[REDACTED DATA]"
		default:
			// The key began before the lines that were fetched.
			if ends && !begins {
				for _, j := range seen[source][max(0, len(seen[source])-maxKeyLines):] {
					if base64Run.MatchString(lines[j].Text) {
						lines[j].Text = "[REDACTED KEY]"
					}
				}
				l.Text = "[REDACTED KEY]"
			}
			if begins && !ends {
				inKey[source] = maxKeyLines
			}
			l.Text = Redact(l.Text)
		}
		lines[i] = l
		seen[source] = append(seen[source], i)
	}
	return lines
}

// redacted returns a copy of in with secrets masked in every free-text field
// that comes from lines and events. It runs before anything is grouped or cut
// short, which would otherwise leave parts of a secret unrecognisable.
func redacted(in Input) Input {
	events := make([]kube.Event, len(in.Events))
	for i, e := range in.Events {
		e.Message = Redact(e.Message)
		events[i] = e
	}
	in.Lines, in.Events = redactLines(in.Lines), events
	return in
}
