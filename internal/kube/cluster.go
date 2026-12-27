package kube

import (
	"context"
	"net/url"
	"sync"
)

// Kinds maps a workload kind to its API path segments.
var Kinds = []struct{ Kind, Group, Resource string }{
	{"Deployment", "/apis/apps/v1", "deployments"},
	{"StatefulSet", "/apis/apps/v1", "statefulsets"},
	{"DaemonSet", "/apis/apps/v1", "daemonsets"},
	{"Job", "/apis/batch/v1", "jobs"},
}

// Path builds a collection path; an empty namespace means all namespaces.
func Path(group, namespace, resource string) string {
	if namespace == "" {
		return group + "/" + resource
	}
	return group + "/namespaces/" + url.PathEscape(namespace) + "/" + resource
}

// Cluster caches what has been looked at, per namespace selection.
type Cluster struct {
	*Client
	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.Mutex
	namespaces *Informer[Namespace]
	views      map[string]*View
	subs       map[chan struct{}]struct{}
}

// View is the watched pods and workloads of one namespace selection.
type View struct {
	Pods      *Informer[Pod]
	Workloads map[string]*Informer[Workload] // by kind
}

// NewCluster wraps a client with caches.
func NewCluster(client *Client) *Cluster {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Cluster{Client: client, ctx: ctx, cancel: cancel, views: map[string]*View{}, subs: map[chan struct{}]struct{}{}}
	c.namespaces = NewInformer[Namespace](ctx, client, "/api/v1/namespaces", c.notify)
	return c
}

// Done is closed when the cluster is shut down.
func (c *Cluster) Done() <-chan struct{} { return c.ctx.Done() }

// Close stops all watches.
func (c *Cluster) Close() {
	c.cancel()
	c.Client.Close()
}

// Namespaces returns the namespace cache.
func (c *Cluster) Namespaces() State[Namespace] { return c.namespaces.Snapshot() }

// View returns the caches for a namespace ("" for all), starting them if needed.
func (c *Cluster) View(namespace string) *View {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.views[namespace]; ok {
		return v
	}
	v := &View{
		Pods:      NewInformer[Pod](c.ctx, c.Client, Path("/api/v1", namespace, "pods"), c.notify),
		Workloads: map[string]*Informer[Workload]{},
	}
	for _, k := range Kinds {
		v.Workloads[k.Kind] = NewInformer[Workload](c.ctx, c.Client, Path(k.Group, namespace, k.Resource), c.notify)
	}
	c.views[namespace] = v
	return v
}

// Subscribe returns a channel that signals when any cache changes.
func (c *Cluster) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	c.mu.Lock()
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.subs, ch)
		c.mu.Unlock()
	}
}

func (c *Cluster) notify() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
