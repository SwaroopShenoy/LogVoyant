package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// Server-sent events carry updates to the browser.
type sse struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func startSSE(w http.ResponseWriter) sse {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	s := sse{w, http.NewResponseController(w)}
	s.rc.Flush()
	return s
}

func (s sse) send(event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// A stuck client must not pin the stream forever.
	s.rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	return s.rc.Flush()
}

type podView struct {
	Namespace  string    `json:"namespace"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Ready      int       `json:"ready"`
	Total      int       `json:"total"`
	Restarts   int       `json:"restarts"`
	Node       string    `json:"node"`
	Created    time.Time `json:"created"`
	Containers []string  `json:"containers"`
}

type workloadView struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Ready     int    `json:"ready"`
	Desired   int    `json:"desired"`

	Containers []string `json:"containers"`
}

type snapshot struct {
	Namespaces []string       `json:"namespaces"`
	Workloads  []workloadView `json:"workloads"`
	Pods       []podView      `json:"pods"`
	Synced     bool           `json:"synced"`
	Errors     []string       `json:"errors"`
}

func takeSnapshot(c *kube.Cluster, view *kube.View) snapshot {
	out := snapshot{Namespaces: []string{}, Workloads: []workloadView{}, Pods: []podView{}, Errors: []string{}}
	seen := map[string]bool{}
	note := func(what string, err error) {
		if err == nil {
			return
		}
		msg := what + ": " + err.Error()
		if !seen[msg] {
			seen[msg] = true
			out.Errors = append(out.Errors, msg)
		}
	}

	namespaces := c.Namespaces()
	for _, n := range namespaces.Items {
		out.Namespaces = append(out.Namespaces, n.Name)
	}
	note("namespaces", namespaces.Err)

	pods := view.Pods.Snapshot()
	out.Synced = pods.Synced || pods.Err != nil
	note("pods", pods.Err)
	for _, p := range pods.Items {
		v := podView{Namespace: p.Namespace, Name: p.Name, Status: p.Reason(), Total: len(p.Spec.Containers),
			Node: p.Spec.NodeName, Created: p.CreationTimestamp, Containers: p.Containers()}
		for _, cs := range p.Status.ContainerStatuses {
			v.Restarts += cs.RestartCount
			if cs.Ready {
				v.Ready++
			}
		}
		out.Pods = append(out.Pods, v)
	}

	for _, k := range kube.Kinds {
		state := view.Workloads[k.Kind].Snapshot()
		note(k.Resource, state.Err)
		out.Synced = out.Synced && (state.Synced || state.Err != nil)
		for _, w := range state.Items {
			v := workloadView{Kind: k.Kind, Namespace: w.Namespace, Name: w.Name, Ready: w.Status.ReadyReplicas, Desired: 1,
				Containers: w.Spec.Template.Spec.Names()}
			switch {
			case k.Kind == "DaemonSet":
				v.Ready, v.Desired = w.Status.NumberReady, w.Status.DesiredNumberScheduled
			case k.Kind == "Job":
				v.Ready = w.Status.Succeeded
				if w.Spec.Completions != nil {
					v.Desired = *w.Spec.Completions
				}
			case w.Spec.Replicas != nil:
				v.Desired = *w.Spec.Replicas
			}
			out.Workloads = append(out.Workloads, v)
		}
	}
	return out
}

// handleWatch pushes the resource tree whenever the cache changes.
func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	cluster, err := s.current(r.URL.Query().Get("connection"))
	if err != nil {
		fail(w, statusOf(err), err)
		return
	}
	namespace := r.URL.Query().Get("namespace")
	changed, cancel := cluster.Subscribe()
	defer cancel()

	s.mu.Lock()
	if s.cluster == cluster && (s.prefs.Namespace != namespace || s.prefs.AllNamespaces != (namespace == "")) {
		s.prefs.Namespace, s.prefs.AllNamespaces = namespace, namespace == ""
		s.save()
	}
	s.mu.Unlock()

	view, release := cluster.View(namespace)
	defer release()
	out := startSSE(w)
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()
	var last string
	for {
		snap := takeSnapshot(cluster, view)
		data, _ := json.Marshal(snap)
		if string(data) != last {
			last = string(data)
			if out.send("snapshot", snap) != nil {
				return
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-cluster.Done():
			return
		case <-keepalive.C:
			if out.send("ping", nil) != nil {
				return
			}
		case <-changed:
			// Coalesce bursts of updates.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
}

// handleLogs streams the logs of a pod, or of all pods of a workload.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	t := targetFrom(q)
	cluster, err := s.current(q.Get("connection"))
	if err == nil {
		err = t.validate()
	}
	if err != nil {
		fail(w, statusOf(err), err)
		return
	}
	tail, err := strconv.Atoi(q.Get("tail"))
	if err != nil || tail <= 0 {
		tail = 200
	}
	since, _ := time.ParseDuration(q.Get("since"))
	opts := kube.LogOptions{Tail: min(tail, 5000), Since: since, Previous: q.Get("previous") == "true"}
	opts.Follow = !opts.Previous

	ctx, cancel := context.WithCancel(r.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	changed, unsubscribe := cluster.Subscribe()
	defer unsubscribe()
	view, release := cluster.View(t.Namespace)
	defer release()
	out := startSSE(w)
	if err := t.wait(ctx, view); err != nil {
		out.send("notice", err.Error())
		out.send("end", nil)
		return
	}
	pods := t.pods(view)
	if len(pods()) == 0 {
		if out.send("notice", "No pods yet for this selection.") != nil {
			return
		}
	}

	lines := make(chan kube.Line, 1000)
	notices := make(chan string, 100)
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		kube.Follow(ctx, cluster.Client, pods, changed, q.Get("container"), opts,
			func(l kube.Line) {
				select {
				case lines <- l:
				case <-ctx.Done():
				}
			},
			func(n string) {
				select {
				case notices <- n:
				default:
				}
			})
	}()

	var batch []kube.Line
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := out.send("lines", batch)
		batch = batch[:0]
		return err
	}
	// The first batch waits longer so that the backlog of several pods can be
	// merged in time order.
	warmup := time.After(700 * time.Millisecond)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	warm := false
	quiet := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cluster.Done():
			return
		case l := <-lines:
			batch = append(batch, l)
			if len(batch) >= 2000 {
				sortByTime(batch)
				if flush() != nil {
					return
				}
			}
		case n := <-notices:
			if out.send("notice", n) != nil {
				return
			}
		case <-warmup:
			warm = true
		case <-ticker.C:
			if warm && len(batch) > 0 {
				sortByTime(batch)
				if flush() != nil {
					return
				}
				quiet = time.Now()
			} else if time.Since(quiet) > 20*time.Second {
				quiet = time.Now()
				if out.send("ping", nil) != nil {
					return
				}
			}
		case <-done:
			for len(lines) > 0 {
				batch = append(batch, <-lines)
			}
			sortByTime(batch)
			err := flush()
			for len(notices) > 0 {
				err = errors.Join(err, out.send("notice", <-notices))
			}
			if err == nil {
				out.send("end", nil)
			}
			return
		}
	}
}

func sortByTime(lines []kube.Line) {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].Time.Before(lines[j].Time) })
}
