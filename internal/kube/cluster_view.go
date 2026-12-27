package kube

import (
	"context"
	"sync"
	"time"
)

// viewIdle is how long an unused view keeps watching, so that switching back
// and forth does not list everything again.
const viewIdle = time.Minute

// View is the watched pods and workloads of one namespace selection.
type View struct {
	Pods      *Informer[Pod]
	Workloads map[string]*Informer[Workload] // by kind

	users int
	stop  context.CancelFunc
	timer *time.Timer
}

// View returns the caches for a namespace ("" for all), starting them if
// needed. Call release when done; unused views stop watching.
func (c *Cluster) View(namespace string) (view *View, release func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.views[namespace]
	if !ok {
		ctx, stop := context.WithCancel(c.ctx)
		v = &View{
			Pods:      NewInformer[Pod](ctx, c.Client, Path("/api/v1", namespace, "pods"), c.notify),
			Workloads: map[string]*Informer[Workload]{},
			stop:      stop,
		}
		for _, k := range Kinds {
			v.Workloads[k.Kind] = NewInformer[Workload](ctx, c.Client, Path(k.Group, namespace, k.Resource), c.notify)
		}
		c.views[namespace] = v
	}
	v.users++
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	var once sync.Once
	return v, func() { once.Do(func() { c.release(namespace, v) }) }
}

func (c *Cluster) release(namespace string, v *View) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v.users--; v.users > 0 {
		return
	}
	v.timer = time.AfterFunc(c.idle, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if v.users == 0 && c.views[namespace] == v {
			delete(c.views, namespace)
			v.stop()
		}
	})
}
