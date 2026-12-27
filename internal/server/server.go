// Package server serves the web UI and its API.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/ai"
	"github.com/SwaroopShenoy/LogVoyant/internal/kube"
)

// Prefs are the non-secret choices remembered between runs.
type Prefs struct {
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
	Namespace  string `json:"namespace"`
	// AllNamespaces tells an empty Namespace apart from an unset one.
	AllNamespaces bool `json:"all_namespaces"`
}

// PrefsPath is a per-user file in the temp directory.
func PrefsPath() string {
	name := "logvoyant"
	if home, err := os.UserHomeDir(); err == nil {
		name += "-" + filepath.Base(home)
	}
	return filepath.Join(os.TempDir(), name, "prefs.json")
}

// LoadPrefs returns remembered choices, or zero values.
func LoadPrefs(path string) Prefs {
	var p Prefs
	if data, err := os.ReadFile(path); err == nil && private(filepath.Dir(path)) {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

// Server holds the current cluster connection.
type Server struct {
	ui        fs.FS
	prefsPath string

	mu      sync.RWMutex
	prefs   Prefs
	config  *kube.Config
	cluster *kube.Cluster
	connErr error
	ai      ai.Settings

	token         string
	ticket        string
	ticketExpires time.Time
}

// New creates a Server and connects using prefs. API requests must carry token.
func New(ui fs.FS, prefsPath string, prefs Prefs, aiSettings ai.Settings, token string) *Server {
	s := &Server{ui: ui, prefsPath: prefsPath, ai: aiSettings, token: token}
	if prefs.Kubeconfig == "" {
		prefs.Kubeconfig = kube.DefaultPath()
	}
	if err := s.connect(prefs); err != nil {
		log.Printf("Not connected: %v", err)
		s.prefs, s.connErr = prefs, err
	}
	return s
}

// connect switches cluster. On failure the previous connection stays.
func (s *Server) connect(p Prefs) error {
	cfg, err := kube.Load(p.Kubeconfig)
	if err != nil {
		return err
	}
	if p.Context == "" || !hasContext(cfg, p.Context) {
		p.Context, p.Namespace, p.AllNamespaces = cfg.DefaultContext(), "", false
	}
	client, err := kube.NewClient(cfg, p.Context)
	if err != nil {
		return err
	}
	if p.Namespace == "" && !p.AllNamespaces {
		p.Namespace = client.Namespace()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cluster != nil {
		s.cluster.Close()
	}
	s.config, s.cluster, s.prefs, s.connErr = cfg, kube.NewCluster(client), p, nil
	s.save()
	return nil
}

func hasContext(cfg *kube.Config, name string) bool {
	for _, c := range cfg.Contexts() {
		if c.Name == name {
			return true
		}
	}
	return false
}

// save writes prefs; callers hold the lock. Losing them is harmless.
func (s *Server) save() {
	data, err := json.Marshal(s.prefs)
	if err != nil || s.prefsPath == "" {
		return
	}
	dir := filepath.Dir(s.prefsPath)
	err = os.MkdirAll(dir, 0o700)
	if err == nil && !private(dir) {
		err = fmt.Errorf("%s is not private to this user", dir)
	}
	if err == nil {
		err = os.WriteFile(s.prefsPath, data, 0o600)
	}
	if err != nil {
		log.Printf("Could not save preferences: %v", err)
	}
}

// Close stops all cluster watches.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cluster != nil {
		s.cluster.Close()
	}
}

var errNotConnected = errors.New("not connected to a cluster")

func (s *Server) current() (*kube.Cluster, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cluster == nil {
		return nil, errNotConnected
	}
	return s.cluster, nil
}

// Handler returns the HTTP handler.
func (s *Server) Handler(base context.Context) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.authed(s.handleStatus))
	mux.HandleFunc("GET /api/files", s.authed(s.handleFiles))
	mux.HandleFunc("POST /api/connect", s.authed(s.handleConnect))
	mux.HandleFunc("POST /api/ai", s.authed(s.handleAI))
	mux.HandleFunc("GET /api/watch", s.authed(s.handleWatch))
	mux.HandleFunc("GET /api/logs", s.authed(s.handleLogs))
	mux.HandleFunc("POST /api/diagnose", s.authed(s.handleDiagnose))
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.Handle("GET /", http.FileServerFS(s.ui))
	return guard(mux)
}

// guard blocks requests a hostile web page could make against a local server:
// DNS rebinding (Host) and cross-site requests (Sec-Fetch-Site, Origin).
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" && r.URL.Path != "/" {
			http.Error(w, "cross-site request", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if origin := r.Header.Get("Origin"); origin != "" {
				if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
					http.Error(w, "cross-origin request", http.StatusForbidden)
					return
				}
			}
			// Forms cannot send this content type without a CORS preflight.
			if r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func isLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func fail(w http.ResponseWriter, status int, err error) {
	respond(w, status, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, err)
		return false
	}
	return true
}
