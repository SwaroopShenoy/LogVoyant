// Package diagnose finds likely problems from pod state, events and log lines.
package diagnose

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// Finding is one likely problem.
type Finding struct {
	Severity string   `json:"severity"` // P0 (worst) to P3
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Fixes    []string `json:"fixes,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
}

// Input is everything known about the selected target.
type Input struct {
	Pods   []kube.Pod
	Events []kube.Event
	Lines  []kube.Line

	Conditions []kube.Condition // of the workload
	ScaledDown bool             // the workload asks for no pods
	Unready    bool             // fewer pods are ready than wanted
	Ready      bool             // every wanted pod is ready
	Node       *kube.Node
	Claim      *kube.Claim
}

type rule struct {
	re       *regexp.Regexp
	severity string
	title    string
	detail   string
	fixes    []string
}

func r(expr, severity, title, detail string, fixes ...string) rule {
	return rule{regexp.MustCompile(`(?i)` + expr), severity, title, detail, fixes}
}

var logRules = []rule{
	r(`\bout of memory\b|OutOfMemoryError|cannot allocate memory|heap limit`, "P0", "Out of memory", "The application ran out of memory.",
		"Raise the memory limit, or the runtime's heap setting", "Profile for leaks or unbounded caches"),
	r(`no space left|disk (is )?full|ENOSPC|disk quota exceeded`, "P0", "Disk full", "A volume or the node disk has no free space.",
		"Check volume and node disk usage", "Grow the volume or prune old data"),
	r(`\bpanic:|segfault|segmentation fault|SIGSEGV|unhandled exception|uncaught exception|nil pointer|NullPointerException|Traceback \(most recent call last\)`, "P0", "Application crash", "The application crashed on an unhandled error.",
		"Find the first stack frame in your own code", "Check recent deployments for regressions"),
	r(`x509|certificate (has expired|is not valid|signed by unknown)|CERTIFICATE_VERIFY_FAILED|TLS handshake (error|fail|timeout)`, "P1", "TLS failure", "Certificate validation or the TLS handshake failed.",
		"Check expiry, chain of trust and hostname"),
	r(`no such host|ENOTFOUND|EAI_AGAIN|could not resolve|name resolution|NXDOMAIN`, "P1", "DNS failure", "A hostname could not be resolved.",
		"Check the service name and namespace", "Check that cluster DNS is healthy"),
	r(`address already in use|EADDRINUSE`, "P1", "Port conflict", "The port is already in use inside the pod.",
		"Check for two containers or processes using the same port"),
	r(`connection refused|ECONNREFUSED`, "P1", "Connection refused", "Nothing is accepting connections at the target address.",
		"Check the target's pods are ready and its Service has endpoints", "Check the port number"),
	r(`timed? ?out\b|ETIMEDOUT|deadline exceeded`, "P2", "Timeouts", "A dependency did not respond in time.",
		"Check the dependency's latency and load", "Check NetworkPolicies"),
	r(`connection reset|ECONNRESET|broken pipe|unexpected EOF`, "P2", "Connections reset", "A peer closed the connection unexpectedly.",
		"Check the peer for restarts", "Align idle timeouts across proxies and clients"),
	r(`deadlock|duplicate key|too many connections|SQLSTATE|relation .+ does not exist`, "P1", "Database error", "A database operation failed.",
		"Check connection limits, migrations and the failing query"),
	r(`unauthori[sz]ed|authentication failed|invalid (token|credentials|api key)|token (has )?expired|(?:\bstatus|\bcode|HTTP/[\d.]+"?)[ =:"]*401\b`, "P2", "Authentication failure", "Credentials were rejected.",
		"Check the Secret holding the credentials is current"),
	r(`permission denied|EACCES|forbidden|(?:\bstatus|\bcode|HTTP/[\d.]+"?)[ =:"]*403\b`, "P2", "Permission denied", "The process lacks permission for an operation.",
		"Check the securityContext, volume ownership and RBAC"),
	r(`rate.?limit|too many requests|(?:\bstatus|\bcode|HTTP/[\d.]+"?)[ =:"]*429\b|throttl`, "P2", "Rate limited", "Requests are being throttled.",
		"Back off exponentially", "Raise the quota"),
	r(`no such file or directory|ENOENT`, "P2", "Missing file", "An expected file is missing.",
		"Check volume mounts and the image contents"),
	r(`(missing|undefined|unset|required) (environment variable|env var|config)|environment variable .+ (not set|missing|required)`, "P1", "Missing configuration", "Required configuration is not set.",
		"Set it in the Deployment, ConfigMap or Secret"),
}

var rank = map[string]int{"P0": 0, "P1": 1, "P2": 2, "P3": 3}

type collector struct {
	order []string
	byKey map[string]*Finding
}

// add merges findings with the same title, collecting distinct evidence.
func (c *collector) add(f Finding, evidence string) {
	got, ok := c.byKey[f.Title]
	if !ok {
		got = &f
		c.byKey[f.Title] = got
		c.order = append(c.order, f.Title)
	}
	if rank[f.Severity] < rank[got.Severity] {
		got.Severity = f.Severity
	}
	if evidence != "" && len(got.Evidence) < 5 && !slices.Contains(got.Evidence, evidence) {
		got.Evidence = append(got.Evidence, evidence)
	}
}

// Run returns findings, most severe first.
func Run(in Input) []Finding {
	in = current(in)
	c := &collector{byKey: map[string]*Finding{}}
	objectFindings(c, in)
	workloadFindings(c, in)
	for _, p := range in.Pods {
		podFindings(c, p)
	}
	for _, e := range in.Events {
		eventFinding(c, e)
	}
	logFindings(c, in.Lines)
	// Say something about a workload that is short of pods for no visible reason.
	if in.Unready && len(c.order) == 0 {
		c.add(Finding{Severity: "P2", Title: "Not all pods are ready", Detail: "It may still be starting or rolling out.",
			Fixes: []string{"Check readiness probes and the newest pods"}}, "")
	}

	out := []Finding{}
	for _, k := range c.order {
		out = append(out, *c.byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Severity] < rank[out[j].Severity] })
	return out
}

func objectFindings(c *collector, in Input) {
	if n := in.Node; n != nil {
		for _, cond := range n.Status.Conditions {
			evidence := strings.TrimSpace(n.Name + ": " + cond.Message)
			switch {
			case cond.Type == "Ready" && cond.Status != "True":
				c.add(Finding{Severity: "P0", Title: "Node not ready", Detail: "Pods on this node may be down.",
					Fixes: []string{"Check the kubelet and the node's network"}}, evidence)
			case cond.Type != "Ready" && cond.Status == "True" && strings.HasSuffix(cond.Type, "Pressure"):
				c.add(Finding{Severity: "P1", Title: "Node under " + cond.Type, Detail: "The node is running out of a resource and may evict pods.",
					Fixes: []string{"Free the resource or move workloads away"}}, evidence)
			}
		}
	}
	if v := in.Claim; v != nil {
		severity, title := "P2", "Volume claim pending"
		if v.Status.Phase == "Lost" {
			severity, title = "P1", "Volume claim lost"
		}
		c.add(Finding{Severity: severity, Title: title, Detail: "Pods that need this volume cannot start.",
			Fixes: []string{"Check the storage class and the provisioner"}}, v.Name)
	}
}

func workloadFindings(c *collector, in Input) {
	if in.ScaledDown {
		c.add(Finding{Severity: "P3", Title: "Scaled to zero", Detail: "The workload asks for no pods.",
			Fixes: []string{"Scale it up if it should be running"}}, "")
		return
	}
	for _, cond := range in.Conditions {
		evidence := strings.TrimSpace(cond.Reason + ": " + cond.Message)
		switch {
		case cond.Type == "Failed" && cond.Status == "True":
			c.add(Finding{Severity: "P1", Title: "Job failed", Detail: "The Job gave up.",
				Fixes: []string{"Read the log of its last pod"}}, evidence)
		case cond.Type == "ReplicaFailure" && cond.Status == "True":
			c.add(Finding{Severity: "P1", Title: "Pods cannot be created", Detail: "Kubernetes refused to create the pods.",
				Fixes: []string{"Check quotas, limit ranges, admission policies and the service account"}}, evidence)
		case cond.Type == "Progressing" && cond.Status == "False":
			c.add(Finding{Severity: "P1", Title: "Rollout stalled", Detail: "The latest rollout is not making progress.",
				Fixes: []string{"Check the newest pods and events"}}, evidence)
		case cond.Type == "Available" && cond.Status == "False":
			c.add(Finding{Severity: "P1", Title: "Workload unavailable", Detail: "Too few pods are available."}, evidence)
		}
	}
}

const oldFailure = 24 * time.Hour

func podFindings(c *collector, p kube.Pod) {
	if p.Status.Reason == "Evicted" {
		c.add(Finding{Severity: "P1", Title: "Pod evicted", Detail: "The node removed the pod, usually to free a resource.",
			Fixes: []string{"Set resource requests that match real use", "Check node memory and disk"}}, p.Name+": "+p.Status.Message)
	}
	for _, cond := range p.Status.Conditions {
		if cond.Type == "PodScheduled" && cond.Status == "False" && cond.Reason == "Unschedulable" {
			c.add(Finding{Severity: "P1", Title: "Pod cannot be scheduled", Detail: "No node satisfies the pod's requirements.",
				Fixes: []string{"Compare resource requests with node capacity", "Check taints, affinity and volume claims"}}, p.Name+": "+cond.Message)
		}
	}
	for _, name := range p.Containers() {
		s := p.ContainerStatus(name)
		where := p.Name + "/" + name
		t := s.State.Terminated
		if t == nil || t.Reason != "OOMKilled" {
			t = s.LastState.Terminated
		}
		if t != nil && t.Reason == "OOMKilled" {
			severity := "P0"
			// The container has been running since, for a long time.
			if s.State.Running != nil && !t.FinishedAt.IsZero() && time.Since(t.FinishedAt) > oldFailure {
				severity = "P3"
			}
			c.add(Finding{Severity: severity, Title: "Container OOMKilled", Detail: "The kernel killed the container for exceeding its memory limit.",
				Fixes: []string{"Raise resources.limits.memory", "Look for a memory leak"}},
				fmt.Sprintf("%s: %d restarts", where, s.RestartCount))
		}
		if t := s.State.Terminated; t != nil && t.ExitCode != 0 {
			c.add(Finding{Severity: "P1", Title: "Container exited with an error", Detail: "A container stopped with a non-zero exit code.",
				Fixes: []string{"Read the end of its log"}},
				fmt.Sprintf("%s: exit %d %s %s", where, t.ExitCode, t.Reason, t.Message))
		}
		w := s.State.Waiting
		if w == nil {
			continue
		}
		evidence := strings.TrimSpace(where + ": " + w.Message)
		switch w.Reason {
		case "CrashLoopBackOff":
			if t := s.LastState.Terminated; t != nil {
				evidence = fmt.Sprintf("%s: last exit %d %s, %d restarts", where, t.ExitCode, t.Reason, s.RestartCount)
			}
			c.add(Finding{Severity: "P0", Title: "Crash loop", Detail: "The container keeps exiting shortly after starting.",
				Fixes: []string{"Read the previous log (tick \"previous\")", "Check config, secrets and liveness probes"}}, evidence)
		case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
			c.add(Finding{Severity: "P1", Title: "Image cannot be pulled", Detail: "Kubernetes cannot fetch the container image.",
				Fixes: []string{"Check the image name and tag", "Check imagePullSecrets and registry access"}}, evidence)
		case "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			c.add(Finding{Severity: "P1", Title: "Container cannot be created", Detail: "The container configuration is invalid.",
				Fixes: []string{"Check that referenced ConfigMaps, Secrets and keys exist"}}, evidence)
		}
	}
}

func eventFinding(c *collector, e kube.Event) {
	if e.Type != "Warning" {
		return
	}
	evidence := fmt.Sprintf("%s: %s", e.InvolvedObject.Name, e.Message)
	switch e.Reason {
	case "FailedScheduling":
		c.add(Finding{Severity: "P1", Title: "Pod cannot be scheduled", Detail: "No node satisfies the pod's requirements.",
			Fixes: []string{"Compare resource requests with node capacity", "Check taints, affinity and volume claims"}}, evidence)
	case "Unhealthy":
		c.add(Finding{Severity: "P2", Title: "Health probe failing", Detail: "A liveness, readiness or startup probe is failing.",
			Fixes: []string{"Check the probe path, port and timing"}}, evidence)
	case "BackOff": // already covered by container state
	case "FailedMount", "FailedAttachVolume":
		c.add(Finding{Severity: "P1", Title: "Volume cannot be mounted", Detail: "A volume, Secret or ConfigMap could not be attached to the pod.",
			Fixes: []string{"Check that it exists and that the claim is bound"}}, evidence)
	case "FailedCreatePodSandBox", "NetworkNotReady":
		c.add(Finding{Severity: "P1", Title: "Pod network setup failed", Detail: "The node could not set up the pod's network or sandbox.",
			Fixes: []string{"Check the network plugin on that node"}}, evidence)
	case "Evicted":
		c.add(Finding{Severity: "P1", Title: "Pod evicted", Detail: "The node removed the pod, usually to free a resource.",
			Fixes: []string{"Set resource requests that match real use", "Check node memory and disk"}}, evidence)
	case "FailedCreate":
		c.add(Finding{Severity: "P1", Title: "Pods cannot be created", Detail: "Kubernetes refused to create the pods.",
			Fixes: []string{"Check quotas, limit ranges, admission policies and the service account"}}, evidence)
	default:
		c.add(Finding{Severity: "P2", Title: "Warning event: " + e.Reason, Detail: "Kubernetes reported a warning."}, evidence)
	}
}

func logFindings(c *collector, lines []kube.Line) {
	var errorLines []kube.Line
	for _, l := range lines {
		// A line without a level may well be an error.
		if l.Level == "INFO" || l.Level == "DEBUG" {
			continue
		}
		if l.Level == "ERROR" || l.Level == "FATAL" {
			errorLines = append(errorLines, l)
		}
		// The cause is near the start of a long line, and matching is not free.
		text := l.Text[:min(len(l.Text), maxRedactBytes)]
		for _, rule := range logRules {
			if !rule.re.MatchString(text) {
				continue
			}
			severity := rule.severity
			// Something that only appears in warnings is not critical.
			if l.Level == "WARN" && rank[severity] < rank["P2"] {
				severity = "P2"
			}
			if l.Level == "UNKNOWN" && rank[severity] < rank["P1"] {
				severity = "P1"
			}
			c.add(Finding{Severity: severity, Title: rule.title, Detail: rule.detail, Fixes: rule.fixes}, l.Pod+": "+clip(l.Text))
			break
		}
	}
	if top := Repeated(errorLines, 5); len(top) > 0 {
		for _, t := range top {
			c.add(Finding{Severity: "P2", Title: "Most frequent errors",
				Detail: fmt.Sprintf("%d error lines in the sample.", len(errorLines))}, t)
		}
	}
}

var (
	variableRe = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b|\b[0-9a-f]{8,}\b|\d+`)
	spaceRe    = regexp.MustCompile(`\s+`)
)

// Repeated groups lines that differ only in numbers and ids, most common first.
func Repeated(lines []kube.Line, n int) []string {
	count := map[string]int{}
	var order []string
	for _, l := range lines {
		s := clip(spaceRe.ReplaceAllString(variableRe.ReplaceAllString(l.Text, "N"), " "))
		if count[s] == 0 {
			order = append(order, s)
		}
		count[s]++
	}
	slices.SortStableFunc(order, func(a, b string) int { return count[b] - count[a] })
	out := []string{}
	for _, s := range order[:min(n, len(order))] {
		out = append(out, fmt.Sprintf("%d× %s", count[s], s))
	}
	return out
}

func clip(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}
