package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/ai"
	"github.com/SwaroopShenoy/LogVoyant/internal/diagnose"
	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

type status struct {
	Prefs
	Connected bool               `json:"connected"`
	Error     string             `json:"error,omitempty"`
	Contexts  []kube.ContextInfo `json:"contexts"`
	Server    string             `json:"server"` // API server of the connected cluster
	AI        aiStatus           `json:"ai"`
}

type aiStatus struct {
	ai.Settings
	HasKey bool `json:"has_key"`
}

func (s *Server) status() status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := status{Prefs: s.prefs, Connected: s.cluster != nil, Contexts: []kube.ContextInfo{},
		AI: aiStatus{s.ai, s.ai.Key != ""}}
	if s.cluster != nil {
		out.Server = s.cluster.Server()
	}
	if s.config != nil {
		out.Contexts = s.config.Contexts()
	}
	if s.connErr != nil {
		out.Error = s.connErr.Error()
	}
	return out
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, s.status())
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	var p Prefs
	if !decode(w, r, &p) {
		return
	}
	s.mu.RLock()
	if p.Kubeconfig == "" {
		p.Kubeconfig = s.prefs.Kubeconfig
	}
	s.mu.RUnlock()
	if err := s.connect(p); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	respond(w, http.StatusOK, s.status())
}

// handleAI sets the provider for this run. Keys are kept in memory only.
func (s *Server) handleAI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		BaseURL  string `json:"base_url"`
		Key      string `json:"key"`
	}
	if !decode(w, r, &req) {
		return
	}
	next := ai.Settings{}
	if req.Provider != "" {
		var err error
		next = ai.Settings{Provider: req.Provider, Model: req.Model, BaseURL: req.BaseURL, Key: req.Key}
		s.mu.RLock()
		// Keep the current key only while it still goes to the same place.
		if next.Key == "" && s.ai.Provider == next.Provider && (next.BaseURL == "" || next.BaseURL == s.ai.BaseURL) {
			next.Key, next.BaseURL = s.ai.Key, s.ai.BaseURL
		}
		s.mu.RUnlock()
		if next, err = ai.FromEnv(next); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
	}
	s.mu.Lock()
	s.ai = next
	s.mu.Unlock()
	respond(w, http.StatusOK, s.status())
}

// target is a workload, a pod, or everything in a namespace.
type target struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

func targetFrom(q url.Values) target {
	return target{q.Get("namespace"), q.Get("kind"), q.Get("name")}
}

func (t target) validate() error {
	if t.Namespace == "" || t.Name == "" {
		return errors.New("namespace and name are required")
	}
	if t.Kind != "Pod" && !slices.ContainsFunc(kube.Kinds, func(k struct{ Kind, Group, Resource string }) bool { return k.Kind == t.Kind }) {
		return fmt.Errorf("unsupported kind %q", t.Kind)
	}
	return nil
}

// pods returns a function listing the target's current pods from the cache.
func (t target) pods(view *kube.View) func() []kube.Pod {
	return func() []kube.Pod {
		var selector kube.Selector
		if t.Kind != "Pod" {
			for _, w := range view.Workloads[t.Kind].Snapshot().Items {
				if w.Namespace == t.Namespace && w.Name == t.Name {
					selector = w.Spec.Selector
				}
			}
		}
		var out []kube.Pod
		for _, p := range view.Pods.Snapshot().Items {
			if p.Namespace == t.Namespace && ((t.Kind == "Pod" && p.Name == t.Name) || selector.Matches(p.Labels)) {
				out = append(out, p)
			}
		}
		return out
	}
}

// wait blocks until the view has loaded what the target needs.
func (t target) wait(ctx context.Context, view *kube.View) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		pods := view.Pods.Snapshot()
		synced, err := pods.Synced, pods.Err
		if w, ok := view.Workloads[t.Kind]; ok {
			state := w.Snapshot()
			synced = synced && state.Synced
			err = errors.Join(err, state.Err)
		}
		if synced {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("timed out waiting for the cluster")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Server) handleDiagnose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		target
		AI bool `json:"ai"`
	}
	if !decode(w, r, &req) {
		return
	}
	cluster, err := s.current()
	if err == nil {
		err = req.validate()
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()

	view := cluster.View(req.Namespace)
	if err := req.wait(ctx, view); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	in, warnings := gather(ctx, cluster, req.target, req.pods(view)())
	if len(in.Pods) == 0 {
		fail(w, http.StatusNotFound, errors.New("no pods found for this target"))
		return
	}
	findings := diagnose.Run(in)
	out := map[string]any{"findings": findings, "pods": len(in.Pods), "lines": len(in.Lines), "warnings": warnings}

	if req.AI {
		s.mu.RLock()
		settings := s.ai
		s.mu.RUnlock()
		if !settings.Enabled() {
			out["ai_error"] = "No AI provider is configured. Open AI settings."
		} else {
			prompt := diagnose.Prompt(fmt.Sprintf("%s %s/%s", req.Kind, req.Namespace, req.Name), in, findings)
			answer, err := ai.Analyze(ctx, settings, prompt)
			if err != nil {
				out["ai_error"] = err.Error()
			} else {
				out["ai"] = answer
			}
		}
	}
	respond(w, http.StatusOK, out)
}

const (
	sampleContainers = 20
	sampleLines      = 150
)

// gather reads recent logs, including the previous run of restarted
// containers, and the events of the target and its pods.
func gather(ctx context.Context, c *kube.Cluster, t target, pods []kube.Pod) (diagnose.Input, []string) {
	in := diagnose.Input{Pods: pods}
	warnings := []string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	// Unhealthy pods first, so they are not the ones cut by the limit.
	ordered := slices.Clone(pods)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Reason() != "Running" && ordered[j].Reason() == "Running" })

	read := func(pod, container string, previous bool) {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var lines []kube.Line
		err := c.Logs(ctx, t.Namespace, pod, container, kube.LogOptions{Tail: sampleLines, Previous: previous},
			func(l kube.Line) { lines = append(lines, l) })
		mu.Lock()
		defer mu.Unlock()
		in.Lines = append(in.Lines, lines...)
		if err != nil && len(warnings) < 5 {
			warnings = append(warnings, fmt.Sprintf("%s/%s: %v", pod, container, err))
		}
	}
	count := 0
	for _, p := range ordered {
		for _, name := range p.Containers() {
			st := p.ContainerStatus(name)
			if count >= sampleContainers || (st.State.Running == nil && st.State.Terminated == nil && st.RestartCount == 0) {
				continue
			}
			count++
			wg.Add(1)
			go read(p.Name, name, false)
			if st.RestartCount > 0 {
				wg.Add(1)
				go read(p.Name, name, true)
			}
		}
	}
	wg.Wait()
	sort.SliceStable(in.Lines, func(i, j int) bool { return in.Lines[i].Time.Before(in.Lines[j].Time) })

	var events kube.List[kube.Event]
	if err := c.Get(ctx, kube.Path("/api/v1", t.Namespace, "events"), url.Values{"limit": {"500"}}, &events); err != nil {
		warnings = append(warnings, "events: "+err.Error())
	}
	names := map[string]bool{t.Name: true}
	for _, p := range pods {
		names[p.Name] = true
	}
	for _, e := range events.Items {
		if names[e.InvolvedObject.Name] {
			in.Events = append(in.Events, e)
		}
	}
	sort.SliceStable(in.Events, func(i, j int) bool { return in.Events[i].LastTimestamp.Before(in.Events[j].LastTimestamp) })
	return in, warnings
}
