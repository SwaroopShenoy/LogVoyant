package diagnose

import (
	"slices"
	"sort"
	"strings"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// Workload is a workload and its kind.
type Workload struct {
	Kind string
	kube.Workload
}

// ScanInput is the state of a namespace, or of a whole cluster. It needs no logs.
type ScanInput struct {
	Pods      []kube.Pod
	Workloads []Workload
	Events    []kube.Event // warnings
	Nodes     []kube.Node
	Claims    []kube.Claim
}

// Problem is what is wrong with one object.
type Problem struct {
	Kind      string    `json:"kind"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	Severity  string    `json:"severity"` // that of the worst finding
	Findings  []Finding `json:"findings"`
	// Diagnosable objects have pods whose logs can be read.
	Diagnosable bool `json:"diagnosable"`
}

type object struct{ kind, namespace, name string }

func problem(o object, in Input, diagnosable bool) (Problem, bool) {
	findings := Run(in)
	if len(findings) == 0 {
		return Problem{}, false
	}
	return Problem{o.kind, o.namespace, o.name, findings[0].Severity, findings, diagnosable}, true
}

// Scan finds what is broken, one entry per workload, lone pod or other object.
func Scan(in ScanInput) []Problem {
	// Events by the object they are about. Those of a Deployment's ReplicaSets
	// belong to the Deployment.
	events := map[object][]kube.Event{}
	deployments := map[object]bool{}
	for _, w := range in.Workloads {
		if w.Kind == "Deployment" {
			deployments[object{w.Kind, w.Namespace, w.Name}] = true
		}
	}
	for _, e := range in.Events {
		o := object{e.InvolvedObject.Kind, e.Namespace, e.InvolvedObject.Name}
		if o.kind == "ReplicaSet" {
			if i := strings.LastIndex(o.name, "-"); i > 0 {
				if owner := (object{"Deployment", o.namespace, o.name[:i]}); deployments[owner] {
					o = owner
				}
			}
		}
		if o.kind == "Node" {
			o.namespace = ""
		}
		events[o] = append(events[o], e)
	}

	out := []Problem{}
	add := func(o object, in Input, diagnosable bool) {
		if p, ok := problem(o, in, diagnosable); ok {
			out = append(out, p)
		}
		delete(events, o)
	}

	owned := map[string]bool{}
	for _, w := range in.Workloads {
		o := object{w.Kind, w.Namespace, w.Name}
		data := Input{Events: events[o], Conditions: w.Status.Conditions,
			ScaledDown: w.Spec.Replicas != nil && *w.Spec.Replicas == 0}
		for _, p := range in.Pods {
			if p.Namespace != w.Namespace || !w.Spec.Selector.Matches(p.Labels) {
				continue
			}
			owned[p.UID] = true
			data.Pods = append(data.Pods, p)
			key := object{"Pod", p.Namespace, p.Name}
			data.Events = append(data.Events, events[key]...)
			delete(events, key)
		}
		// Scaled to zero on purpose is not a problem.
		data.ScaledDown = data.ScaledDown && len(data.Events) > 0
		ready, desired := w.Counts()
		data.Unready = w.Kind != "Job" && ready < desired
		add(o, data, true)
	}
	for _, p := range in.Pods {
		if !owned[p.UID] {
			o := object{"Pod", p.Namespace, p.Name}
			add(o, Input{Pods: []kube.Pod{p}, Events: events[o]}, true)
		}
	}
	for _, n := range in.Nodes {
		o := object{"Node", "", n.Name}
		add(o, Input{Events: events[o], Node: &n}, false)
	}
	for _, c := range in.Claims {
		if c.Status.Phase == "Pending" || c.Status.Phase == "Lost" {
			o := object{"PersistentVolumeClaim", c.Namespace, c.Name}
			add(o, Input{Events: events[o], Claim: &c}, false)
		}
	}
	// Anything else with warnings: Services, autoscalers, CronJobs and so on.
	// Events of pods that are gone are left out.
	rest := make([]object, 0, len(events))
	for o := range events {
		if o.kind != "Pod" {
			rest = append(rest, o)
		}
	}
	slices.SortFunc(rest, func(a, b object) int {
		return strings.Compare(a.kind+"/"+a.namespace+"/"+a.name, b.kind+"/"+b.namespace+"/"+b.name)
	})
	for _, o := range rest {
		add(o, Input{Events: events[o]}, false)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Severity] < rank[out[j].Severity] })
	return out
}
