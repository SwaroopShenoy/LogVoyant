package kube

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// MaxStreams bounds the container logs followed for one request.
const MaxStreams = 40

// Follow reads the logs of every container selected by pick, attaching to pods
// and restarted containers as they appear. changed signals pod updates.
// Without opts.Follow it returns once the existing logs have been read.
func Follow(ctx context.Context, c *Client, pods func() []Pod, changed <-chan struct{}, container string,
	opts LogOptions, emit func(Line), notice func(string)) {

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		started  = map[string]bool{}
		running  int
		limited  bool
		finished = make(chan struct{}, 1)
	)
	defer wg.Wait()

	attach := func() {
		for _, p := range pods() {
			for _, name := range p.Containers() {
				if container != "" && name != container {
					continue
				}
				status := p.ContainerStatus(name)
				// Nothing to read until the container has run.
				if status.State.Running == nil && status.State.Terminated == nil && status.RestartCount == 0 {
					continue
				}
				if opts.Previous && status.RestartCount == 0 {
					continue
				}
				key := fmt.Sprintf("%s/%s/%d", p.UID, name, status.RestartCount)

				mu.Lock()
				if started[key] {
					mu.Unlock()
					continue
				}
				if running >= MaxStreams {
					if !limited {
						limited = true
						notice(fmt.Sprintf("Showing the first %d containers. Select a pod to see the others.", MaxStreams))
					}
					mu.Unlock()
					continue
				}
				started[key] = true
				running++
				mu.Unlock()

				wg.Add(1)
				go func(namespace, pod string) {
					defer wg.Done()
					defer func() {
						mu.Lock()
						running--
						mu.Unlock()
						select {
						case finished <- struct{}{}:
						default:
						}
					}()
					err := followOne(ctx, c, namespace, pod, name, opts, emit, func() bool {
						return slices.ContainsFunc(pods(), func(q Pod) bool {
							s := q.ContainerStatus(name)
							return q.Name == pod && s.RestartCount == status.RestartCount && s.State.Running != nil
						})
					})
					if err != nil && ctx.Err() == nil {
						notice(fmt.Sprintf("%s/%s: %v", pod, name, err))
						mu.Lock()
						delete(started, key) // retry on the next pod change
						mu.Unlock()
					}
				}(p.Namespace, p.Name)
			}
		}
	}

	attach()
	if !opts.Follow {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-finished:
			continue
		}
		attach()
	}
}

// followOne reads one container log, resuming if the connection drops while
// the container is still running.
func followOne(ctx context.Context, c *Client, namespace, pod, container string, opts LogOptions,
	emit func(Line), alive func() bool) error {

	var last time.Time
	for {
		err := c.Logs(ctx, namespace, pod, container, opts, func(l Line) {
			// sinceTime has one-second precision, so drop repeats after resuming.
			if !opts.SinceTime.IsZero() && !l.Time.After(opts.SinceTime) {
				return
			}
			last = l.Time
			emit(l)
		})
		if !opts.Follow || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
		if !alive() {
			return err
		}
		if !last.IsZero() {
			opts.SinceTime = last
		}
	}
}
