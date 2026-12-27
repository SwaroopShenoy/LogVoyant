package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/ai"
)

const testToken = "test-token-0123456789"

// fakeCluster serves one deployment with one running pod.
func fakeCluster(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, path := r.URL.Query(), r.URL.Path
		list := func(item string) { fmt.Fprintf(w, `{"metadata":{"resourceVersion":"1"},"items":[%s]}`, item) }
		switch {
		case strings.HasSuffix(path, "/log"):
			fmt.Fprint(w, "2026-01-02T03:04:05Z ERROR connection refused\n")
			if q.Get("follow") == "true" {
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
		case q.Get("watch") == "true":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case strings.HasSuffix(path, "/pods"):
			list(`{"metadata":{"uid":"p1","name":"web-1","namespace":"shop","labels":{"app":"web"}},
				"spec":{"containers":[{"name":"app"}]},
				"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true,"state":{"running":{}}}]}}`)
		case strings.HasSuffix(path, "/deployments"):
			list(`{"metadata":{"uid":"d1","name":"web","namespace":"shop"},"spec":{"replicas":1,"selector":{"matchLabels":{"app":"web"}}}}`)
		default:
			list("")
		}
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })

	path := filepath.Join(t.TempDir(), "config")
	cfg := fmt.Sprintf(`
clusters: [{name: c, cluster: {server: %q}}]
contexts: [{name: test, context: {cluster: c, namespace: shop}}]
`, srv.URL)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// get and post send the token, as the UI does.
func send(t *testing.T, method, url, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set(tokenHeader, testToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func start(t *testing.T) string {
	app := New(fstest.MapFS{}, "", Prefs{Kubeconfig: fakeCluster(t)}, ai.Settings{}, testToken)
	srv := httptest.NewServer(app.Handler(context.Background()))
	t.Cleanup(func() { app.Close(); srv.CloseClientConnections(); srv.Close() })
	return srv.URL
}

// readUntil reads an event stream until a line contains want.
func readUntil(t *testing.T, url, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set(tokenHeader, testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.Contains(sc.Text(), want) {
			return
		}
	}
	t.Fatalf("%s: never saw %q", url, want)
}

func TestWatchLogsAndDiagnose(t *testing.T) {
	base := start(t)
	readUntil(t, base+"/api/watch?namespace=shop", `"name":"web-1"`)
	readUntil(t, base+"/api/logs?namespace=shop&kind=Deployment&name=web", `"pod":"web-1"`)

	resp := send(t, "POST", base+"/api/diagnose", `{"namespace":"shop","kind":"Deployment","name":"web"}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Connection refused") {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestHealth(t *testing.T) {
	resp := send(t, "GET", start(t)+"/api/health?namespace=shop", "")
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"pods":1`) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

// Whatever the problem list names, diagnosing it must find too.
func TestProblemsAndDiagnoseAgree(t *testing.T) {
	cluster := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := func(item string) { fmt.Fprintf(w, `{"metadata":{"resourceVersion":"1"},"items":[%s]}`, item) }
		switch {
		case r.URL.Query().Get("watch") == "true":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case strings.HasSuffix(r.URL.Path, "/deployments"):
			list(`{"metadata":{"uid":"d","name":"web","namespace":"shop"},"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}}}},
				{"metadata":{"uid":"e","name":"api","namespace":"shop"},"spec":{"replicas":1,"selector":{"matchLabels":{"app":"api"}}}}`)
		case strings.HasSuffix(r.URL.Path, "/events") && r.URL.Query().Get("fieldSelector") == "type=Warning":
			list(`{"metadata":{"namespace":"shop"},"type":"Warning","reason":"FailedCreate","message":"exceeded quota",
				"involvedObject":{"kind":"ReplicaSet","name":"web-abc"}}`)
		default:
			list("")
		}
	}))
	t.Cleanup(func() { cluster.CloseClientConnections(); cluster.Close() })
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte(fmt.Sprintf("clusters: [{name: c, cluster: {server: %q}}]\ncontexts: [{name: test, context: {cluster: c}}]\n", cluster.URL)), 0o600)
	app := New(fstest.MapFS{}, "", Prefs{Kubeconfig: path}, ai.Settings{}, testToken)
	srv := httptest.NewServer(app.Handler(context.Background()))
	t.Cleanup(func() { app.Close(); srv.CloseClientConnections(); srv.Close() })

	type finding struct{ Title string }
	var health struct {
		Problems []struct {
			Kind, Namespace, Name string
			Findings              []finding
		}
	}
	resp := send(t, "GET", srv.URL+"/api/health?namespace=shop", "")
	json.NewDecoder(resp.Body).Decode(&health)
	resp.Body.Close()
	if len(health.Problems) != 2 {
		t.Fatalf("%+v", health)
	}
	for _, p := range health.Problems {
		var got struct{ Findings []finding }
		resp := send(t, "POST", srv.URL+"/api/diagnose", fmt.Sprintf(`{"namespace":%q,"kind":%q,"name":%q}`, p.Namespace, p.Kind, p.Name))
		json.NewDecoder(resp.Body).Decode(&got)
		resp.Body.Close()
		for _, want := range p.Findings {
			if !slices.Contains(got.Findings, want) {
				t.Errorf("%s: %q is listed but not diagnosed: %+v", p.Name, want.Title, got.Findings)
			}
		}
	}
}

func TestFiles(t *testing.T) {
	base := start(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "staging.yaml"), []byte("token: do-not-show"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp := send(t, "GET", base+"/api/files?dir="+url.QueryEscape(dir), "")
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "staging.yaml") || strings.Contains(string(body), "do-not-show") {
		t.Errorf("listing: %s", body)
	}
}

func TestAllNamespacesIsRemembered(t *testing.T) {
	path := fakeCluster(t)
	for _, all := range []bool{true, false} {
		app := New(fstest.MapFS{}, "", Prefs{Kubeconfig: path, Context: "test", AllNamespaces: all}, ai.Settings{}, testToken)
		if got := app.status().Namespace; (got == "") != all {
			t.Errorf("all=%v: namespace %q", all, got)
		}
		app.Close()
	}
}

func TestTokenIsRequired(t *testing.T) {
	app := New(fstest.MapFS{}, "", Prefs{Kubeconfig: fakeCluster(t)}, ai.Settings{}, testToken)
	srv := httptest.NewServer(app.Handler(context.Background()))
	t.Cleanup(func() { app.Close(); srv.CloseClientConnections(); srv.Close() })

	status := func(method, path, body string) int {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, path := range []string{"/api/status", "/api/files", "/api/watch", "/api/logs?token=wrong"} {
		if got := status("GET", path, ""); got != 401 {
			t.Errorf("GET %s: %d", path, got)
		}
	}
	for _, path := range []string{"/api/connect", "/api/ai", "/api/diagnose"} {
		// The query parameter is only for event streams.
		if got := status("POST", path+"?token="+testToken, "{}"); got != 401 {
			t.Errorf("POST %s: %d", path, got)
		}
	}
	if got := status("GET", "/api/status?token="+testToken, ""); got != 200 {
		t.Errorf("token refused: %d", got)
	}
	login := `{"ticket":"` + app.LaunchTicket() + `"}`
	if first, again := status("POST", "/api/login", login), status("POST", "/api/login", login); first != 200 || again != 401 {
		t.Errorf("ticket: first %d, again %d", first, again)
	}
}

func TestGuard(t *testing.T) {
	base := start(t)
	for name, mutate := range map[string]func(*http.Request){
		"rebinding host": func(r *http.Request) { r.Host = "evil.example" },
		"cross origin":   func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"form post":      func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		"cross site":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		req, _ := http.NewRequest("POST", base+"/api/connect", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(tokenHeader, testToken)
		mutate(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%s allowed: %d", name, resp.StatusCode)
		}
	}
}
