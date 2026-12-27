package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Client talks to one cluster. It can only issue GET requests.
type Client struct {
	base      string
	namespace string
	user      userConfig
	http      *http.Client
	transport *http.Transport

	mu     sync.Mutex
	token  string
	cert   *tls.Certificate
	expiry time.Time
	execOK bool
}

// StatusError is a non-200 reply from the API server.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string { return fmt.Sprintf("%d: %s", e.Code, e.Message) }

// Code returns the API status code of err, or 0.
func Code(err error) int {
	var s *StatusError
	if errors.As(err, &s) {
		return s.Code
	}
	return 0
}

// NewClient builds a client for the named context.
func NewClient(cfg *Config, name string) (*Client, error) {
	ctx, ok := cfg.contexts[name]
	if !ok {
		return nil, fmt.Errorf("context %q not found", name)
	}
	cluster, ok := cfg.clusters[ctx.Cluster]
	if !ok || cluster.Server == "" {
		return nil, fmt.Errorf("context %q has no cluster server", name)
	}
	user := cfg.users[ctx.User]
	if user.AuthProvider != nil && user.Token == "" && user.Exec == nil {
		return nil, fmt.Errorf("the %q auth-provider is not supported; switch this user to an exec plugin", user.AuthProvider.Name)
	}

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cluster.TLSServerName, InsecureSkipVerify: cluster.Insecure}
	ca, err := inline(cluster.CAData, cluster.CA)
	if err != nil {
		return nil, fmt.Errorf("cluster CA: %w", err)
	}
	if len(ca) > 0 && !cluster.Insecure {
		tlsCfg.RootCAs = x509.NewCertPool()
		if !tlsCfg.RootCAs.AppendCertsFromPEM(ca) {
			return nil, errors.New("cluster CA: no certificates found")
		}
	}

	c := &Client{base: strings.TrimRight(cluster.Server, "/"), namespace: ctx.Namespace, user: user}

	certPEM, err := inline(user.ClientCertData, user.ClientCert)
	if err != nil {
		return nil, fmt.Errorf("client certificate: %w", err)
	}
	keyPEM, err := inline(user.ClientKeyData, user.ClientKey)
	if err != nil {
		return nil, fmt.Errorf("client key: %w", err)
	}
	if len(certPEM) > 0 {
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("client certificate: %w", err)
		}
		c.cert = &pair
	}
	tlsCfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.cert == nil {
			return &tls.Certificate{}, nil
		}
		return c.cert, nil
	}

	proxy := http.ProxyFromEnvironment
	if cluster.ProxyURL != "" {
		u, err := url.Parse(cluster.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("proxy-url: %w", err)
		}
		proxy = http.ProxyURL(u)
	}
	// One HTTP/2 connection carries lists, watches and log streams. Pings
	// detect a dead connection under otherwise quiet streams.
	c.transport = &http.Transport{
		Proxy:               proxy,
		TLSClientConfig:     tlsCfg,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		HTTP2:               &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second},
	}
	c.http = &http.Client{
		Transport: c.transport,
		// Never carry credentials to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

// Close drops idle connections.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// Namespace is the context's default namespace, possibly empty.
func (c *Client) Namespace() string { return c.namespace }

// Server is the URL of the API server.
func (c *Client) Server() string { return c.base }

// Stream issues a GET and returns the response body.
func (c *Client) Stream(ctx context.Context, path string, query url.Values) (io.ReadCloser, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
		if err != nil {
			return nil, err
		}
		req.URL.RawQuery = query.Encode()
		req.Header.Set("Accept", "application/json, */*")
		req.Header.Set("User-Agent", "logvoyant")
		if err := c.authorize(ctx, req); err != nil {
			return nil, err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		// An exec credential can be revoked before it expires: refresh once.
		if resp.StatusCode == http.StatusUnauthorized && c.user.Exec != nil && attempt == 0 {
			c.mu.Lock()
			c.execOK = false
			c.mu.Unlock()
			continue
		}
		var status struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &status) != nil || status.Message == "" {
			status.Message = http.StatusText(resp.StatusCode)
		}
		return nil, &StatusError{resp.StatusCode, status.Message}
	}
}

// Get decodes a JSON resource.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := c.Stream(ctx, path, query)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(body).Decode(out)
}

func (c *Client) authorize(ctx context.Context, req *http.Request) error {
	u := c.user
	if u.As != "" {
		req.Header.Set("Impersonate-User", u.As)
		for _, g := range u.AsGroups {
			req.Header.Add("Impersonate-Group", g)
		}
	}
	switch {
	case u.Token != "":
		req.Header.Set("Authorization", "Bearer "+u.Token)
	case u.TokenFile != "":
		data, err := os.ReadFile(u.TokenFile)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(data)))
	case u.Exec != nil:
		token, err := c.execCredential(ctx)
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	case u.Username != "":
		req.SetBasicAuth(u.Username, u.Password)
	}
	return nil
}

// execCredential runs the kubeconfig's credential plugin (EKS, GKE, AKS, OIDC)
// and caches the result until shortly before it expires.
func (c *Client) execCredential(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.execOK && (c.expiry.IsZero() || time.Until(c.expiry) > time.Minute) {
		return c.token, nil
	}

	e := c.user.Exec
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.Command, e.Args...)
	info, _ := json.Marshal(map[string]any{"apiVersion": e.APIVersion, "kind": "ExecCredential", "spec": map[string]any{"interactive": false}})
	cmd.Env = append(os.Environ(), "KUBERNETES_EXEC_INFO="+string(info))
	for _, v := range e.Env {
		cmd.Env = append(cmd.Env, v.Name+"="+v.Value)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(err, exec.ErrNotFound) && e.InstallHint != "" {
			msg = e.InstallHint
		}
		return "", fmt.Errorf("credential plugin %s: %w %s", e.Command, err, msg)
	}

	var cred struct {
		Status struct {
			Token                 string    `json:"token"`
			ClientCertificateData string    `json:"clientCertificateData"`
			ClientKeyData         string    `json:"clientKeyData"`
			ExpirationTimestamp   time.Time `json:"expirationTimestamp"`
		} `json:"status"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &cred); err != nil {
		return "", fmt.Errorf("credential plugin %s returned invalid output", e.Command)
	}
	if cred.Status.ClientCertificateData != "" {
		pair, err := tls.X509KeyPair([]byte(cred.Status.ClientCertificateData), []byte(cred.Status.ClientKeyData))
		if err != nil {
			return "", err
		}
		c.cert = &pair
		c.transport.CloseIdleConnections()
	}
	c.token, c.expiry, c.execOK = cred.Status.Token, cred.Status.ExpirationTimestamp, true
	return c.token, nil
}
