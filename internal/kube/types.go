package kube

import (
	"slices"
	"time"
)

// Only the fields LogVoyant reads are decoded.

// Meta is object metadata.
type Meta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	UID               string            `json:"uid"`
	ResourceVersion   string            `json:"resourceVersion"`
	CreationTimestamp time.Time         `json:"creationTimestamp"`
	DeletionTimestamp *time.Time        `json:"deletionTimestamp"`
	Labels            map[string]string `json:"labels"`
}

func (m Meta) meta() Meta { return m }

// Object is anything with metadata.
type Object interface{ meta() Meta }

// Namespace is a namespace.
type Namespace struct {
	Meta `json:"metadata"`
}

// ContainerState holds at most one of its fields.
type ContainerState struct {
	Waiting *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"waiting"`
	Running    *struct{} `json:"running"`
	Terminated *struct {
		Reason     string    `json:"reason"`
		Message    string    `json:"message"`
		ExitCode   int       `json:"exitCode"`
		FinishedAt time.Time `json:"finishedAt"`
	} `json:"terminated"`
}

// ContainerStatus is the runtime status of a container.
type ContainerStatus struct {
	Name         string         `json:"name"`
	Ready        bool           `json:"ready"`
	RestartCount int            `json:"restartCount"`
	State        ContainerState `json:"state"`
	LastState    ContainerState `json:"lastState"`
}

// ContainerName names a container in a pod spec.
type ContainerName struct {
	Name string `json:"name"`
}

// PodSpec is the part of a pod spec shared with workload templates.
type PodSpec struct {
	NodeName       string          `json:"nodeName"`
	Containers     []ContainerName `json:"containers"`
	InitContainers []ContainerName `json:"initContainers"`
}

// Names lists init containers then containers.
func (s PodSpec) Names() []string {
	var names []string
	for _, c := range append(slices.Clone(s.InitContainers), s.Containers...) {
		names = append(names, c.Name)
	}
	return names
}

// Pod is a pod.
type Pod struct {
	Meta   `json:"metadata"`
	Spec   PodSpec `json:"spec"`
	Status struct {
		Phase                 string            `json:"phase"`
		Reason                string            `json:"reason"`
		ContainerStatuses     []ContainerStatus `json:"containerStatuses"`
		InitContainerStatuses []ContainerStatus `json:"initContainerStatuses"`
		Message               string            `json:"message"`
		Conditions            []Condition       `json:"conditions"`
	} `json:"status"`
}

// Containers lists init containers then containers.
func (p *Pod) Containers() []string { return p.Spec.Names() }

// ContainerStatus returns the status of a container, or the zero value.
func (p *Pod) ContainerStatus(name string) ContainerStatus {
	for _, s := range append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...) {
		if s.Name == name {
			return s
		}
	}
	return ContainerStatus{Name: name}
}

// Reason is the short status shown by kubectl, such as CrashLoopBackOff.
func (p *Pod) Reason() string {
	if p.DeletionTimestamp != nil {
		return "Terminating"
	}
	for _, s := range append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...) {
		if w := s.State.Waiting; w != nil && w.Reason != "" {
			return w.Reason
		}
		if t := s.State.Terminated; t != nil && t.ExitCode != 0 && t.Reason != "" {
			return t.Reason
		}
	}
	if p.Status.Reason != "" {
		return p.Status.Reason
	}
	return p.Status.Phase
}

// Selector is a label selector.
type Selector struct {
	MatchLabels      map[string]string `json:"matchLabels"`
	MatchExpressions []struct {
		Key      string   `json:"key"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	} `json:"matchExpressions"`
}

// Matches reports whether labels satisfy the selector. An empty selector
// matches nothing.
func (s Selector) Matches(labels map[string]string) bool {
	if len(s.MatchLabels) == 0 && len(s.MatchExpressions) == 0 {
		return false
	}
	for k, v := range s.MatchLabels {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	for _, e := range s.MatchExpressions {
		v, ok := labels[e.Key]
		switch e.Operator {
		case "In":
			if !ok || !slices.Contains(e.Values, v) {
				return false
			}
		case "NotIn":
			if ok && slices.Contains(e.Values, v) {
				return false
			}
		case "Exists":
			if !ok {
				return false
			}
		case "DoesNotExist":
			if ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Workload is a Deployment, StatefulSet, DaemonSet or Job.
type Workload struct {
	Meta `json:"metadata"`
	Spec struct {
		Replicas    *int     `json:"replicas"`
		Completions *int     `json:"completions"`
		Selector    Selector `json:"selector"`
		Template    struct {
			Spec PodSpec `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ReadyReplicas          int `json:"readyReplicas"`
		NumberReady            int `json:"numberReady"`
		DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		Succeeded              int `json:"succeeded"`

		Conditions []Condition `json:"conditions"`
	} `json:"status"`
}

// Condition is one aspect of a workload's state.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Counts returns how many pods are ready and how many are wanted.
func (w *Workload) Counts() (ready, desired int) {
	switch {
	case w.Status.DesiredNumberScheduled > 0 || w.Status.NumberReady > 0:
		return w.Status.NumberReady, w.Status.DesiredNumberScheduled
	case w.Spec.Replicas != nil:
		return w.Status.ReadyReplicas, *w.Spec.Replicas
	}
	return w.Status.ReadyReplicas, 0
}

// Node is a cluster node.
type Node struct {
	Meta   `json:"metadata"`
	Status struct {
		Conditions []Condition `json:"conditions"`
	} `json:"status"`
}

// Claim is a PersistentVolumeClaim.
type Claim struct {
	Meta   `json:"metadata"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

// Event is a core/v1 event.
type Event struct {
	Meta           `json:"metadata"`
	Type           string    `json:"type"`
	Reason         string    `json:"reason"`
	Message        string    `json:"message"`
	Count          int       `json:"count"`
	LastTimestamp  time.Time `json:"lastTimestamp"`
	EventTime      time.Time `json:"eventTime"`
	InvolvedObject struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"involvedObject"`
}

// When is the time of the latest occurrence. Newer kinds of event only set
// eventTime.
func (e *Event) When() time.Time {
	if !e.LastTimestamp.IsZero() {
		return e.LastTimestamp
	}
	return e.EventTime
}

// List is a page of objects.
type List[T any] struct {
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
		Continue        string `json:"continue"`
	} `json:"metadata"`
	Items []T `json:"items"`
}
