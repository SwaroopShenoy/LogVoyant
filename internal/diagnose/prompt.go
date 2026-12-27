package diagnose

import (
	"fmt"
	"strings"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

const maxPromptBytes = 24 << 10

// Prompt describes the target for a language model, redacted and size-limited.
func Prompt(target string, in Input) string {
	in = redacted(in)
	findings := Run(in)
	// The model sees only what the rules consider still true.
	in = current(in)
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
		fmt.Fprintf(&head, "- %s %s: %s\n", f.Severity, f.Title, clip(Redact(strings.Join(f.Evidence, " | "))))
	}
	for _, c := range in.Conditions {
		fmt.Fprintf(&head, "- condition %s=%s %s: %s\n", c.Type, c.Status, c.Reason, clip(Redact(c.Message)))
	}
	head.WriteString("\n## Events\n")
	for _, e := range in.Events[max(0, len(in.Events)-20):] {
		fmt.Fprintf(&head, "- %s %s %s%s: %s\n", e.Type, e.Reason, e.InvolvedObject.Name, age(e), clip(e.Message))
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

// age says when and how often, so that the model can weigh the warning.
func age(e kube.Event) string {
	if e.When().IsZero() {
		return ""
	}
	s := fmt.Sprintf(" (last seen %d min ago", int(time.Since(e.When()).Minutes()))
	if e.Count > 1 {
		s += fmt.Sprintf(", %d times", e.Count)
	}
	return s + ")"
}
