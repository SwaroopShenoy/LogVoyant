package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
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
	// Connection identifies this connection in later requests.
	Connection string   `json:"connection"`
	AI         aiStatus `json:"ai"`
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
		out.Server, out.Connection = s.cluster.Server(), s.connection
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
	if err := s.connect(p, true); err != nil {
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

// pending is an AI request the user has been shown but not yet confirmed.
type pending struct {
	id, connection string
	target         target
	settings       ai.Settings
	prompt         string
	reply          map[string]any
}

func (s *Server) handleDiagnose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		target
		Connection string `json:"connection"`
		AI         bool   `json:"ai"`
		// Approve is the id of a preview the user agreed to send.
		Approve string `json:"approve"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.mu.RLock()
	connection, settings := s.connection, s.ai
	s.mu.RUnlock()
	cluster, err := s.current(req.Connection)
	if err == nil {
		err = req.validate()
	}
	if err != nil {
		fail(w, statusOf(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	if req.Approve != "" {
		s.send(ctx, w, req.Approve, req.target)
		return
	}

	view, release := cluster.View(req.Namespace)
	defer release()
	if err := req.wait(ctx, view); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	var workload *kube.Workload
	if req.Kind != "Pod" {
		for _, item := range view.Workloads[req.Kind].Snapshot().Items {
			if item.Namespace == req.Namespace && item.Name == req.Name {
				workload = &item
			}
		}
	}
	pods := req.pods(view)()
	// A workload with no pods is often the problem to explain.
	if len(pods) == 0 && workload == nil {
		fail(w, http.StatusNotFound, fmt.Errorf("%s %s/%s was not found", req.Kind, req.Namespace, req.Name))
		return
	}
	in, read, warnings := gather(ctx, cluster, req.target, pods)
	if workload != nil {
		in.About(diagnose.Workload{Kind: req.Kind, Workload: *workload})
	}
	findings := diagnose.Run(in)
	out := map[string]any{"findings": findings, "pods": len(in.Pods), "lines": len(in.Lines), "warnings": warnings,
		"containers_read": read.done, "containers": read.total}

	if req.AI && !settings.Enabled() {
		out["ai_error"] = "No AI provider is configured. Open AI settings."
	} else if req.AI {
		// Nothing is sent yet: the user sees exactly what would be. The prompt
		// is built without the lock, which every other request needs.
		p := &pending{id: rand.Text(), connection: connection, target: req.target, settings: settings,
			prompt: diagnose.Prompt(fmt.Sprintf("%s %s/%s", req.Kind, req.Namespace, req.Name), in), reply: maps.Clone(out)}
		s.mu.Lock()
		switched := connection != s.connection
		if !switched {
			s.pending = p
		}
		s.mu.Unlock()
		if switched {
			fail(w, http.StatusConflict, errSwitched)
			return
		}
		out["preview"] = map[string]string{"id": p.id, "provider": settings.Provider, "model": settings.Model,
			"url": settings.BaseURL, "text": p.prompt}
	}
	respond(w, http.StatusOK, out)
}

// send passes a confirmed preview to the provider, unchanged and only once.
func (s *Server) send(ctx context.Context, w http.ResponseWriter, id string, t target) {
	s.mu.Lock()
	p := s.pending
	ok := p != nil && equal(id, p.id) && p.connection == s.connection && p.target == t
	if ok {
		s.pending = nil
	}
	s.mu.Unlock()
	if !ok {
		fail(w, http.StatusConflict, errors.New("this preview has expired; click Ask AI again"))
		return
	}
	answer, err := ai.Analyze(ctx, p.settings, p.prompt)
	if err != nil {
		p.reply["ai_error"] = err.Error()
	} else {
		p.reply["ai"] = answer
	}
	respond(w, http.StatusOK, p.reply)
}

const (
	sampleContainers = 20
	sampleLines      = 150
)

// replicaSetOf matches <deployment>-<hash>, where the hash has no dash.
func replicaSetOf(e kube.Event, deployment string) bool {
	hash, ok := strings.CutPrefix(e.InvolvedObject.Name, deployment+"-")
	return ok && e.InvolvedObject.Kind == "ReplicaSet" && !strings.Contains(hash, "-")
}

// coverage is how many of the containers that have logs were read.
type coverage struct{ done, total int }

// gather reads recent logs, including the previous run of restarted
// containers, and the events of the target and its pods.
func gather(ctx context.Context, c *kube.Cluster, t target, pods []kube.Pod) (diagnose.Input, coverage, []string) {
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
	var covered coverage
	for _, p := range ordered {
		for _, name := range p.Containers() {
			st := p.ContainerStatus(name)
			if st.State.Running == nil && st.State.Terminated == nil && st.RestartCount == 0 {
				continue
			}
			if covered.total++; covered.done >= sampleContainers {
				continue
			}
			covered.done++
			wg.Add(1)
			go read(p.Name, name, false)
			if st.RestartCount > 0 {
				wg.Add(1)
				go read(p.Name, name, true)
			}
		}
	}
	wg.Wait()
	if covered.done < covered.total {
		warnings = append(warnings, fmt.Sprintf("Only %d of %d containers had their logs read, unhealthy ones first. Diagnose a single pod to see another.", covered.done, covered.total))
	}
	sort.SliceStable(in.Lines, func(i, j int) bool { return in.Lines[i].Time.Before(in.Lines[j].Time) })

	// The same warnings the problem list reads.
	events, err := listAll[kube.Event](ctx, c, kube.Path("/api/v1", t.Namespace, "events"),
		url.Values{"fieldSelector": {"type=Warning"}}, maxEvents)
	if err != nil {
		warnings = append(warnings, "events: "+err.Error())
	}
	names := map[string]bool{}
	for _, p := range pods {
		names[p.Name] = true
	}
	for _, e := range events {
		kind, name := e.InvolvedObject.Kind, e.InvolvedObject.Name
		// A Deployment reports why it has no pods on its ReplicaSets.
		if (kind == "Pod" && names[name]) || (kind == t.Kind && name == t.Name) ||
			(t.Kind == "Deployment" && replicaSetOf(e, t.Name)) {
			in.Events = append(in.Events, e)
		}
	}
	sort.SliceStable(in.Events, func(i, j int) bool { return in.Events[i].When().Before(in.Events[j].When()) })
	return in, covered, warnings
}
