package kube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestForbiddenLogsAreReportedOnce(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(403)
	}))
	defer srv.Close()
	client, err := NewClient(kubeconfig(t, srv.URL, "{token: tok}"), "test")
	if err != nil {
		t.Fatal(err)
	}
	var pod Pod
	pod.Name, pod.UID = "p", "1"
	pod.Spec.Containers = []ContainerName{{"a"}, {"b"}}
	for _, name := range []string{"a", "b"} {
		st := ContainerStatus{Name: name}
		st.State.Running = &struct{}{}
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, st)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	changed := make(chan struct{})
	go func() {
		for ctx.Err() == nil {
			select {
			case changed <- struct{}{}:
			case <-ctx.Done():
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	var notices []string
	Follow(ctx, client, func() []Pod { return []Pod{pod} }, changed, "", LogOptions{Follow: true},
		func(Line) {}, func(n string) { notices = append(notices, n) })

	if len(notices) != 1 || !strings.Contains(notices[0], "403") || requests.Load() != 2 {
		t.Errorf("%d requests, notices %q", requests.Load(), notices)
	}
}

func TestRepeatedGoneBacksOff(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") == "true" {
			w.WriteHeader(410)
			return
		}
		lists.Add(1)
		w.Write([]byte(`{"metadata":{"resourceVersion":"1"},"items":[]}`))
	}))
	defer srv.Close()
	client, err := NewClient(kubeconfig(t, srv.URL, "{token: tok}"), "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	NewInformer[Pod](ctx, client, "/api/v1/pods", func() {})
	<-ctx.Done()
	if n := lists.Load(); n < 2 || n > 3 {
		t.Errorf("%d lists in 1.5s", n)
	}
}

func TestUnusedViewsAreClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
	}))
	defer srv.Close()
	client, err := NewClient(kubeconfig(t, srv.URL, "{token: tok}"), "test")
	if err != nil {
		t.Fatal(err)
	}
	c := NewCluster(client)
	defer c.Close()
	c.idle = 20 * time.Millisecond
	count := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.views)
	}

	_, first := c.View("a")
	_, second := c.View("a")
	first()
	first() // releasing twice counts once
	time.Sleep(100 * time.Millisecond)
	if count() != 1 {
		t.Fatal("closed a view that is in use")
	}
	second()
	time.Sleep(200 * time.Millisecond)
	if count() != 0 {
		t.Fatal("unused view kept")
	}
}
