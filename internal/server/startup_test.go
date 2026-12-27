package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/SwaroopShenoy/LogVoyant/internal/ai"
)

func TestStartupChoices(t *testing.T) {
	path := fakeCluster(t)
	open := func(p Prefs) status {
		app := New(fstest.MapFS{}, "", p, ai.Settings{}, testToken)
		defer app.Close()
		return app.status()
	}

	if got := open(Prefs{Kubeconfig: path, Namespace: "other", KeepNamespace: true}); got.Namespace != "other" {
		t.Errorf("--namespace on a first run: %q", got.Namespace)
	}
	if got := open(Prefs{Kubeconfig: path, Context: "gone", Namespace: "old"}); got.Context != "test" || got.Namespace != "shop" {
		t.Errorf("stale remembered context: %q %q", got.Context, got.Namespace)
	}
	if got := open(Prefs{Kubeconfig: path, Context: "gone", Namespace: "other", KeepNamespace: true}); got.Namespace != "other" {
		t.Errorf("--namespace with a stale context: %q", got.Namespace)
	}
	if err := CheckContext(path, "tset"); err == nil || !strings.Contains(err.Error(), "test") {
		t.Errorf("mistyped --context: %v", err)
	}

	t.Chdir(filepath.Dir(path))
	if got := open(Prefs{Kubeconfig: "config"}); !filepath.IsAbs(got.Kubeconfig) {
		t.Errorf("relative path kept: %q", got.Kubeconfig)
	}
	saved := filepath.Join(t.TempDir(), "p", "prefs.json")
	os.MkdirAll(filepath.Dir(saved), 0o700)
	os.WriteFile(saved, []byte(`{"kubeconfig":"staging.yaml"}`), 0o600)
	if got := LoadPrefs(saved); got.Kubeconfig != "" {
		t.Errorf("relative path loaded: %q", got.Kubeconfig)
	}
}

func TestStaleConnectionIsRefused(t *testing.T) {
	base := start(t)
	var st status
	resp := send(t, "GET", base+"/api/status", "")
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()

	codes := func() []int {
		var out []int
		for _, r := range []*http.Response{
			send(t, "GET", base+"/api/watch?connection="+st.Connection, ""),
			send(t, "GET", base+"/api/logs?namespace=shop&kind=Pod&name=web-1&previous=true&connection="+st.Connection, ""),
			send(t, "POST", base+"/api/diagnose", `{"namespace":"shop","kind":"Pod","name":"web-1","connection":"`+st.Connection+`"}`),
		} {
			r.Body.Close()
			out = append(out, r.StatusCode)
		}
		return out
	}
	for _, code := range codes() {
		if code != 200 {
			t.Fatalf("current connection refused: %d", code)
		}
	}
	send(t, "POST", base+"/api/connect", `{"context":"test"}`).Body.Close()
	for _, code := range codes() {
		if code != 409 {
			t.Errorf("stale connection: %d", code)
		}
	}
	bad := send(t, "POST", base+"/api/connect", `{"context":"nope"}`)
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Errorf("unknown context accepted: %d", bad.StatusCode)
	}
}

func TestAIIsSentOnlyAfterConfirmation(t *testing.T) {
	var calls atomic.Int32
	var sent string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Messages []struct{ Content string }
		}
		json.NewDecoder(r.Body).Decode(&body)
		sent = body.Messages[1].Content
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"summary\":\"done\"}"}}]}`)
	}))
	defer model.Close()
	app := New(fstest.MapFS{}, "", Prefs{Kubeconfig: fakeCluster(t)},
		ai.Settings{Provider: "openai", Model: "m", BaseURL: model.URL}, testToken)
	srv := httptest.NewServer(app.Handler(t.Context()))
	t.Cleanup(func() { app.Close(); srv.CloseClientConnections(); srv.Close() })

	post := func(extra string) (out struct {
		Preview struct{ ID, Text string }
		AI      ai.Answer
	}, code int) {
		r := send(t, "POST", srv.URL+"/api/diagnose", `{"namespace":"shop","kind":"Deployment","name":"web","ai":true`+extra+`}`)
		defer r.Body.Close()
		json.NewDecoder(r.Body).Decode(&out)
		return out, r.StatusCode
	}
	first, _ := post("")
	if calls.Load() != 0 || first.Preview.ID == "" {
		t.Fatalf("sent without confirmation: %d calls", calls.Load())
	}
	done, _ := post(`,"approve":"` + first.Preview.ID + `"`)
	if done.AI.Summary != "done" || sent != first.Preview.Text {
		t.Errorf("answer %+v; sent text differs: %v", done.AI, sent != first.Preview.Text)
	}
	if _, code := post(`,"approve":"` + first.Preview.ID + `"`); code != 409 || calls.Load() != 1 {
		t.Errorf("preview reused: %d, %d calls", code, calls.Load())
	}
}
