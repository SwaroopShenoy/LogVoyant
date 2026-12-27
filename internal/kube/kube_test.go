package kube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseLine(t *testing.T) {
	for in, level := range map[string]string{
		"2026-01-02T03:04:05.5Z ERROR boom":            "ERROR",
		"2026-01-02T03:04:05Z level=warn msg=x":        "WARN",
		`{"level":"error","msg":"x"}`:                  "ERROR",
		"E0102 03:04:05.000000 1 x.go:1] sync failed":  "ERROR",
		"panic: runtime error":                         "FATAL",
		"an information booth":                         "UNKNOWN",
		"\x1b[31mFATAL\x1b[0m could not start service": "FATAL",
	} {
		if got := ParseLine(in).Level; got != level {
			t.Errorf("ParseLine(%q) level = %s, want %s", in, got, level)
		}
	}
	l := ParseLine("2026-01-02T03:04:05.5Z hello")
	if l.Text != "hello" || l.Time.Second() != 5 {
		t.Errorf("timestamp not split: %+v", l)
	}
}

func TestSelector(t *testing.T) {
	s := Selector{MatchLabels: map[string]string{"app": "a"}}
	if !s.Matches(map[string]string{"app": "a", "x": "y"}) || s.Matches(map[string]string{"app": "b"}) {
		t.Error("matchLabels")
	}
	if (Selector{}).Matches(map[string]string{"app": "a"}) {
		t.Error("an empty selector must match nothing")
	}
}

func kubeconfig(t *testing.T, server, user string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	data := fmt.Sprintf(`
current-context: test
clusters: [{name: c, cluster: {server: %q}}]
users: [{name: u, user: %s}]
contexts: [{name: test, context: {cluster: c, user: u, namespace: shop}}]
`, server, user)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestInvalidKubeconfigDoesNotEchoContents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte("supersecretvalue"), 0o600)
	_, err := Load(path)
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Errorf("got %v", err)
	}
}

func TestClientInformerAndLogs(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/log"):
			fmt.Fprint(w, "2026-01-02T03:04:05Z one\n2026-01-02T03:04:06Z "+strings.Repeat("x", 3*maxLineBytes)+"\n2026-01-02T03:04:07Z two\n")
		case r.URL.Query().Get("watch") == "true":
			fmt.Fprintln(w, `{"type":"ADDED","object":{"metadata":{"uid":"2","name":"b","resourceVersion":"2"}}}`)
			fmt.Fprintln(w, `{"type":"DELETED","object":{"metadata":{"uid":"1","name":"a","resourceVersion":"3"}}}`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			fmt.Fprint(w, `{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"uid":"1","name":"a"}}]}`)
		}
	}))
	defer srv.Close()

	client, err := NewClient(kubeconfig(t, srv.URL, "{token: tok}"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if client.Namespace() != "shop" {
		t.Error("namespace")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	inf := NewInformer[Pod](ctx, client, "/api/v1/pods", func() {})
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := inf.Snapshot()
		if len(s.Items) == 1 && s.Items[0].Name == "b" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("watch not applied: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}

	var lines []Line
	if err := client.Logs(ctx, "shop", "p", "c", LogOptions{}, func(l Line) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || lines[2].Text != "two" || len(lines[1].Text) > maxLineBytes {
		t.Errorf("lines: %d", len(lines))
	}
	mu.Lock()
	defer mu.Unlock()
	for _, m := range methods {
		if m != http.MethodGet {
			t.Errorf("non-GET request: %s", m)
		}
	}
}
