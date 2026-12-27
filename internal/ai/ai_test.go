package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

const answer = `{"summary":"s","root_cause":"r","severity":"P1","fixes":["f"]}`

func TestProviders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, _ := json.Marshal(answer)
		switch r.URL.Path {
		case "/messages":
			if r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") == "" {
				w.WriteHeader(401)
				return
			}
			fmt.Fprintf(w, `{"stop_reason":"end_turn","content":[{"type":"thinking"},{"type":"text","text":%s}]}`, text)
		case "/chat/completions":
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, text)
		}
	}))
	defer srv.Close()
	for _, provider := range []string{"anthropic", "openai"} {
		a, err := Analyze(context.Background(), Settings{Provider: provider, Model: "m", BaseURL: srv.URL, Key: "k"}, "p")
		if err != nil || a.Summary != "s" || a.Severity != "P1" {
			t.Errorf("%s: %+v %v", provider, a, err)
		}
	}
}

func TestEnvKeyStaysWithItsProvider(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "env-key")
	if s, err := FromEnv(Settings{}); err != nil || s.Enabled() {
		t.Fatalf("an environment key alone turned AI on: %+v %v", s, err)
	}
	s, err := FromEnv(Settings{Provider: "anthropic"})
	if err != nil || s.Key != "env-key" || s.Model == "" {
		t.Fatalf("%+v %v", s, err)
	}
	if s, _ := FromEnv(Settings{Provider: "anthropic", Key: "given"}); s.Key != "given" {
		t.Error("a given key must win over the environment")
	}
	s, _ = FromEnv(Settings{Provider: "anthropic", BaseURL: "https://elsewhere.example"})
	if s.Key != "" {
		t.Error("environment key sent to a custom URL")
	}
	if _, err := FromEnv(Settings{Provider: "openai", Model: "m", BaseURL: "http://remote.example", Key: "k"}); err == nil {
		t.Error("key over plain http accepted")
	}
}
