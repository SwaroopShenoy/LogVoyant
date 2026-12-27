package kube

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"sync"
	"time"
)

// Informer keeps a local copy of a resource: list once, then watch. Reads are
// served from memory.
type Informer[T Object] struct {
	mu     sync.RWMutex
	items  map[string]T
	synced bool
	err    error
}

// State is a snapshot of an informer.
type State[T Object] struct {
	Items  []T
	Synced bool
	Err    error
}

// NewInformer starts watching path until ctx ends. changed is called after
// every update and must not block.
func NewInformer[T Object](ctx context.Context, c *Client, path string, changed func()) *Informer[T] {
	i := &Informer[T]{items: map[string]T{}}
	go i.run(ctx, c, path, changed)
	return i
}

// Snapshot returns the items sorted by namespace and name.
func (i *Informer[T]) Snapshot() State[T] {
	i.mu.RLock()
	defer i.mu.RUnlock()
	s := State[T]{Items: make([]T, 0, len(i.items)), Synced: i.synced, Err: i.err}
	for _, v := range i.items {
		s.Items = append(s.Items, v)
	}
	sort.Slice(s.Items, func(a, b int) bool {
		x, y := s.Items[a].meta(), s.Items[b].meta()
		if x.Namespace != y.Namespace {
			return x.Namespace < y.Namespace
		}
		return x.Name < y.Name
	})
	return s
}

func (i *Informer[T]) run(ctx context.Context, c *Client, path string, changed func()) {
	backoff, gone := time.Second, 0
	for ctx.Err() == nil {
		version, err := i.list(ctx, c, path)
		if err == nil {
			backoff = time.Second
			changed()
			for err == nil && ctx.Err() == nil {
				version, err = i.watch(ctx, c, path, version, changed)
				if err == nil {
					gone = 0
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		if Code(err) == 410 {
			// Our version is too old: list again, at once the first time only.
			if gone++; gone > 1 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second << min(gone-2, 6)):
				}
			}
			continue
		}
		i.mu.Lock()
		i.err = err
		i.mu.Unlock()
		changed()
		if code := Code(err); code == 401 || code == 403 || code == 404 {
			backoff = time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (i *Informer[T]) list(ctx context.Context, c *Client, path string) (string, error) {
	items := map[string]T{}
	query := url.Values{"limit": {"500"}}
	for {
		var page List[T]
		if err := c.Get(ctx, path, query, &page); err != nil {
			return "", err
		}
		for _, item := range page.Items {
			items[item.meta().UID] = item
		}
		if page.Metadata.Continue == "" {
			i.mu.Lock()
			i.items, i.synced, i.err = items, true, nil
			i.mu.Unlock()
			return page.Metadata.ResourceVersion, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
}

func (i *Informer[T]) watch(ctx context.Context, c *Client, path, version string, changed func()) (string, error) {
	started := time.Now()
	body, err := c.Stream(ctx, path, url.Values{
		"watch": {"true"}, "resourceVersion": {version},
		"allowWatchBookmarks": {"true"}, "timeoutSeconds": {"300"},
	})
	if err != nil {
		return version, err
	}
	defer body.Close()

	dec := json.NewDecoder(body)
	for {
		var event struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if err := dec.Decode(&event); err != nil {
			// The server ends watches routinely; resume from the last version.
			if time.Since(started) < time.Second {
				return version, errors.New("watch closed immediately")
			}
			return version, nil
		}
		if event.Type == "ERROR" {
			var status struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(event.Object, &status)
			return version, &StatusError{status.Code, status.Message}
		}
		var item T
		if err := json.Unmarshal(event.Object, &item); err != nil {
			return version, err
		}
		m := item.meta()
		version = m.ResourceVersion
		if event.Type == "BOOKMARK" {
			continue
		}
		i.mu.Lock()
		if event.Type == "DELETED" {
			delete(i.items, m.UID)
		} else {
			i.items[m.UID] = item
		}
		i.mu.Unlock()
		changed()
	}
}
