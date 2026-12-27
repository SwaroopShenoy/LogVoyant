package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/diagnose"
	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

const (
	maxEvents   = 2000
	maxProblems = 100
)

// listAll reads a collection page by page, up to about max items.
func listAll[T any](ctx context.Context, c *kube.Cluster, path string, query url.Values, max int) ([]T, error) {
	var out []T
	query.Set("limit", "500")
	for {
		var page kube.List[T]
		if err := c.Get(ctx, path, query, &page); err != nil {
			return out, err
		}
		out = append(out, page.Items...)
		if page.Metadata.Continue == "" || len(out) >= max {
			return out, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
}

// waitView blocks until every cache has loaded or failed.
func waitView(ctx context.Context, view *kube.View) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		pods := view.Pods.Snapshot()
		done := pods.Synced || pods.Err != nil
		for _, k := range kube.Kinds {
			state := view.Workloads[k.Kind].Snapshot()
			done = done && (state.Synced || state.Err != nil)
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("timed out waiting for the cluster")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// handleHealth reports what is broken in a namespace, or everywhere, from
// cluster state and warning events alone.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	namespace := r.URL.Query().Get("namespace")
	cluster, err := s.current(r.URL.Query().Get("connection"))
	if err != nil {
		fail(w, statusOf(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	view, release := cluster.View(namespace)
	defer release()
	if err := waitView(ctx, view); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}

	// Missing permission for one kind must not hide the rest.
	warnings := []string{}
	// incomplete means that the main sources of problems could not be read.
	incomplete := false
	note := func(what string, err error) {
		if err != nil {
			incomplete = incomplete || (what != "nodes" && what != "volume claims")
			warnings = append(warnings, what+": "+err.Error())
		}
	}
	var in diagnose.ScanInput
	pods := view.Pods.Snapshot()
	note("pods", pods.Err)
	in.Pods = pods.Items
	for _, k := range kube.Kinds {
		state := view.Workloads[k.Kind].Snapshot()
		note(k.Resource, state.Err)
		for _, item := range state.Items {
			in.Workloads = append(in.Workloads, diagnose.Workload{Kind: k.Kind, Workload: item})
		}
	}
	in.Events, err = listAll[kube.Event](ctx, cluster, kube.Path("/api/v1", namespace, "events"),
		url.Values{"fieldSelector": {"type=Warning"}}, maxEvents)
	note("events", err)
	in.Claims, err = listAll[kube.Claim](ctx, cluster, kube.Path("/api/v1", namespace, "persistentvolumeclaims"), url.Values{}, maxEvents)
	note("volume claims", err)
	// Nodes belong to no namespace, and many accounts may not list them.
	in.Nodes, err = listAll[kube.Node](ctx, cluster, "/api/v1/nodes", url.Values{}, maxEvents)
	note("nodes", err)

	problems := diagnose.Scan(in)
	total := len(problems)
	respond(w, http.StatusOK, map[string]any{
		"problems": problems[:min(total, maxProblems)], "total": total,
		"pods": len(in.Pods), "workloads": len(in.Workloads), "warnings": warnings, "incomplete": incomplete,
	})
}
