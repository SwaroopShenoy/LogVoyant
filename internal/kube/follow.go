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
		denied   bool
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
					report := func(err error) { notice(fmt.Sprintf("%s/%s: %v", pod, name, err)) }
					err := followOne(ctx, c, namespace, pod, name, opts, emit, func() bool {
						return slices.ContainsFunc(pods(), func(q Pod) bool {
							s := q.ContainerStatus(name)
							return q.Name == pod && s.RestartCount == status.RestartCount && s.State.Running != nil
						})
					}, report)
					if err == nil || ctx.Err() != nil {
						return
					}
					// Without permission, say so once and do not try again.
					if code := Code(err); code == 401 || code == 403 {
						mu.Lock()
						defer mu.Unlock()
						if !denied {
							denied = true
							notice(fmt.Sprintf("Cannot read logs: %v", err))
						}
						return
					}
					report(err)
					mu.Lock()
					delete(started, key) // retry on the next pod change
					mu.Unlock()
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
// the container is still running. The first failure is reported; a refusal is
// returned at once.
func followOne(ctx context.Context, c *Client, namespace, pod, container string, opts LogOptions,
	emit func(Line), alive func() bool, report func(error)) error {

	var last time.Time
	wait, told := 2*time.Second, false
	for {
		err := c.Logs(ctx, namespace, pod, container, opts, func(l Line) {
			// sinceTime has one-second precision, so drop repeats after resuming.
			if !opts.SinceTime.IsZero() && !l.Time.After(opts.SinceTime) {
				return
			}
			last, wait = l.Time, 2*time.Second
			emit(l)
		})
		if !opts.Follow || ctx.Err() != nil {
			return err
		}
		if code := Code(err); code == 401 || code == 403 || code == 404 {
			return err
		}
		if err != nil && !told {
			told = true
			report(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		if err != nil {
			wait = min(wait*2, 30*time.Second)
		}
		if !alive() {
			if told {
				return nil
			}
			return err
		}
		if !last.IsZero() {
			opts.SinceTime = last
		}
	}
}
