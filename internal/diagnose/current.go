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

// A liveness probe that restarted a container matters for a while afterwards.
const recentProbe = 10 * time.Minute

// current drops what is no longer true. Events stay for about an hour, long
// after the pod they complain about has recovered.
func current(in Input) Input {
	// A Job that succeeded does not care about its earlier attempts.
	finished := map[string]bool{}
	if slices.ContainsFunc(in.Conditions, func(c kube.Condition) bool { return c.Type == "Complete" && c.Status == "True" }) {
		var pods []kube.Pod
		for _, p := range in.Pods {
			if p.Status.Phase == "Failed" {
				finished[p.Name] = true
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
		if in.Ready && e.Reason == "FailedCreate" {
			continue
		}
		if e.InvolvedObject.Kind == "Pod" {
			if finished[e.InvolvedObject.Name] {
				continue
			}
			if p, ok := pods[e.InvolvedObject.Name]; ok && resolved(e, p) {
				continue
			}
		}
		events = append(events, e)
	}
	in.Events = events
	return in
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
		ready, restarts := len(p.Status.ContainerStatuses) > 0, 0
		for _, s := range p.Status.ContainerStatuses {
			ready = ready && s.Ready
			restarts += s.RestartCount
		}
		return ready && (restarts == 0 || time.Since(e.When()) > recentProbe)
	}
	return false
}
