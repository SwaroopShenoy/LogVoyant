package diagnose

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

const maxPromptBytes = 24 << 10

// Best-effort masking of common secret shapes before anything leaves the machine.
var secretRules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED KEY]"},
	{regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api[_-]?key|authorization)["']?\s*[=:]\s*["']?(?:bearer\s+|basic\s+)?)[^\s"',;&]+`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(?i)(bearer\s+)[a-z0-9._~+/=-]{8,}`), "${1}[REDACTED]"},
	{regexp.MustCompile(`([a-z][a-z0-9+.-]*://[^/\s:@]*:)[^/\s@]+@`), "${1}[REDACTED]@"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "[REDACTED JWT]"},
	{regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), "[REDACTED AWS KEY]"},
}

// Redact masks secrets.
func Redact(s string) string {
	for _, r := range secretRules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// Prompt describes the target for a language model, redacted and size-limited.
func Prompt(target string, in Input, findings []Finding) string {
	var head strings.Builder
	fmt.Fprintf(&head, "Target: %s\n\n## Pods\n", target)
	for _, p := range in.Pods[:min(20, len(in.Pods))] {
		restarts := 0
		for _, s := range p.Status.ContainerStatuses {
			restarts += s.RestartCount
		}
		fmt.Fprintf(&head, "- %s: %s, %d restarts\n", p.Name, p.Reason(), restarts)
	}
	head.WriteString("\n## Rule findings\n")
	for _, f := range findings {
		fmt.Fprintf(&head, "- %s %s: %s\n", f.Severity, f.Title, clip(strings.Join(f.Evidence, " | ")))
	}
	head.WriteString("\n## Events\n")
	for _, e := range in.Events[max(0, len(in.Events)-20):] {
		fmt.Fprintf(&head, "- %s %s %s: %s\n", e.Type, e.Reason, e.InvolvedObject.Name, clip(e.Message))
	}

	// Fill what is left with the newest log lines.
	var recent []string
	size := head.Len()
	for i := len(in.Lines) - 1; i >= 0; i-- {
		l := in.Lines[i]
		s := fmt.Sprintf("%s %s/%s %s %s\n", l.Time.Format(time.TimeOnly), l.Pod, l.Container, l.Level, clip(l.Text))
		if size += len(s); size > maxPromptBytes {
			break
		}
		recent = append(recent, s)
	}
	head.WriteString("\n## Recent log lines\n")
	for i := len(recent) - 1; i >= 0; i-- {
		head.WriteString(recent[i])
	}
	return Redact(head.String())
}
