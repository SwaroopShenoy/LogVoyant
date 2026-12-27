package diagnose

import (
	"slices"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// About records what the workload says about itself. The problem list and the
// diagnosis of one workload both use it, so that they agree.
func (in *Input) About(w Workload) {
	in.Conditions = w.Status.Conditions
	in.ScaledDown = w.Spec.Replicas != nil && *w.Spec.Replicas == 0
	if w.Kind != "Job" {
		ready, desired := w.Counts()
		in.Unready = ready < desired
		in.Ready = desired > 0 && ready >= desired
	}
}

const (
	// A warning not repeated for this long is over, unless its subject is still
	// short of something.
	staleAfter = 15 * time.Minute
	// Failing probes are normal while a pod starts, unless they keep failing.
	startup       = 5 * time.Minute
	startupErrors = 10
	// How long a probe warning of a ready pod stays relevant.
	recentProbe = 10 * time.Minute
)

// current drops what is no longer true. Events stay for about an hour, long
// after what they complain about has recovered.
func current(in Input) Input {
	completed := slices.ContainsFunc(in.Conditions, func(c kube.Condition) bool { return c.Type == "Complete" && c.Status == "True" })
	// A Job that succeeded does not care about its earlier attempts, nor a
	// workload with all its pods about evicted ones that were left behind.
	gone := map[string]bool{}
	if completed || in.Ready {
		var pods []kube.Pod
		for _, p := range in.Pods {
			if p.Status.Phase == "Failed" {
				gone[p.Name] = true
			} else {
				pods = append(pods, p)
			}
		}
		in.Pods = pods
	}

	pods := map[string]kube.Pod{}
	for _, p := range in.Pods {
		pods[p.Name] = p
	}
	var events []kube.Event
	for _, e := range in.Events {
		if (in.Ready || completed) && e.Reason == "FailedCreate" {
			continue
		}
		// Whether what the event is about is still not working.
		broken := in.Unready
		if e.InvolvedObject.Kind == "Pod" {
			if gone[e.InvolvedObject.Name] {
				continue
			}
			if p, ok := pods[e.InvolvedObject.Name]; ok {
				if resolved(e, p) {
					continue
				}
				broken = !ready(p)
			}
		}
		if !broken && !e.When().IsZero() && time.Since(e.When()) > staleAfter {
			continue
		}
		events = append(events, e)
	}
	in.Events = events
	return in
}

func ready(p kube.Pod) bool {
	for _, s := range p.Status.ContainerStatuses {
		if !s.Ready {
			return false
		}
	}
	return len(p.Status.ContainerStatuses) > 0
}

// resolved reports whether the pod has got past what the event complains about.
func resolved(e kube.Event, p kube.Pod) bool {
	started := p.Status.Phase == "Running" || p.Status.Phase == "Succeeded"
	switch e.Reason {
	case "FailedScheduling":
		return started || p.Spec.NodeName != ""
	case "FailedMount", "FailedAttachVolume", "FailedCreatePodSandBox", "NetworkNotReady":
		return started
	case "Unhealthy":
		// A readiness probe can fail on and off without restarting anything,
		// so being ready right now says little about a recent warning.
		if !ready(p) {
			return false
		}
		starting := !p.CreationTimestamp.IsZero() && e.When().Sub(p.CreationTimestamp) < startup && e.Count < startupErrors
		return starting || time.Since(e.When()) > recentProbe
	}
	return false
}
