// Package kube is a small, read-only Kubernetes API client.
package kube

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type clusterConfig struct {
	Server        string `yaml:"server"`
	CA            string `yaml:"certificate-authority"`
	CAData        string `yaml:"certificate-authority-data"`
	Insecure      bool   `yaml:"insecure-skip-tls-verify"`
	TLSServerName string `yaml:"tls-server-name"`
	ProxyURL      string `yaml:"proxy-url"`
}

type execConfig struct {
	APIVersion string   `yaml:"apiVersion"`
	Command    string   `yaml:"command"`
	Args       []string `yaml:"args"`
	Env        []struct {
		Name  string `yaml:"name"`
		Value string `yaml:"value"`
	} `yaml:"env"`
	InstallHint string `yaml:"installHint"`
}

type userConfig struct {
	ClientCert     string      `yaml:"client-certificate"`
	ClientCertData string      `yaml:"client-certificate-data"`
	ClientKey      string      `yaml:"client-key"`
	ClientKeyData  string      `yaml:"client-key-data"`
	Token          string      `yaml:"token"`
	TokenFile      string      `yaml:"tokenFile"`
	Username       string      `yaml:"username"`
	Password       string      `yaml:"password"`
	Exec           *execConfig `yaml:"exec"`
	AuthProvider   *struct {
		Name string `yaml:"name"`
	} `yaml:"auth-provider"`
	As       string   `yaml:"as"`
	AsGroups []string `yaml:"as-groups"`
}

type contextConfig struct {
	Cluster   string `yaml:"cluster"`
	User      string `yaml:"user"`
	Namespace string `yaml:"namespace"`
}

type fileConfig struct {
	CurrentContext string `yaml:"current-context"`
	Clusters       []struct {
		Name    string        `yaml:"name"`
		Cluster clusterConfig `yaml:"cluster"`
	} `yaml:"clusters"`
	Users []struct {
		Name string     `yaml:"name"`
		User userConfig `yaml:"user"`
	} `yaml:"users"`
	Contexts []struct {
		Name    string        `yaml:"name"`
		Context contextConfig `yaml:"context"`
	} `yaml:"contexts"`
}

// Config is one or more merged kubeconfig files.
type Config struct {
	CurrentContext string
	clusters       map[string]clusterConfig
	users          map[string]userConfig
	contexts       map[string]contextConfig
}

// ContextInfo describes a selectable context.
type ContextInfo struct {
	Name      string `json:"name"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
}

// DefaultPath returns $KUBECONFIG, or ~/.kube/config.
func DefaultPath() string {
	if p := os.Getenv("KUBECONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kube", "config")
}

// Load reads a kubeconfig path or an OS path list. As in kubectl, the first
// file to define a name wins.
func Load(pathList string) (*Config, error) {
	c := &Config{clusters: map[string]clusterConfig{}, users: map[string]userConfig{}, contexts: map[string]contextConfig{}}
	loaded := 0
	paths := filepath.SplitList(pathList)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) && len(paths) > 1 {
				continue
			}
			return nil, err
		}
		if err := c.merge(data, filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		loaded++
	}
	if loaded == 0 || len(c.contexts) == 0 {
		return nil, fmt.Errorf("no kubeconfig contexts found in %q", pathList)
	}
	return c, nil
}

func (c *Config) merge(data []byte, dir string) error {
	var f fileConfig
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&f); err != nil {
		// The YAML error can quote file contents, which may hold credentials.
		return errors.New("not a valid kubeconfig")
	}
	abs := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dir, *p)
		}
	}
	for _, e := range f.Clusters {
		if _, ok := c.clusters[e.Name]; !ok {
			abs(&e.Cluster.CA)
			c.clusters[e.Name] = e.Cluster
		}
	}
	for _, e := range f.Users {
		if _, ok := c.users[e.Name]; !ok {
			u := e.User
			abs(&u.ClientCert)
			abs(&u.ClientKey)
			abs(&u.TokenFile)
			if u.Exec != nil && strings.ContainsAny(u.Exec.Command, `/\`) {
				abs(&u.Exec.Command)
			}
			c.users[e.Name] = u
		}
	}
	for _, e := range f.Contexts {
		if _, ok := c.contexts[e.Name]; !ok {
			c.contexts[e.Name] = e.Context
		}
	}
	if c.CurrentContext == "" {
		c.CurrentContext = f.CurrentContext
	}
	return nil
}

// Contexts lists the contexts by name.
func (c *Config) Contexts() []ContextInfo {
	out := []ContextInfo{}
	for name, ctx := range c.contexts {
		out = append(out, ContextInfo{Name: name, Cluster: ctx.Cluster, Namespace: ctx.Namespace})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// DefaultContext is the current context, or the first one.
func (c *Config) DefaultContext() string {
	if _, ok := c.contexts[c.CurrentContext]; ok {
		return c.CurrentContext
	}
	return c.Contexts()[0].Name
}

// inline returns the base64 data if set, else the file contents.
func inline(data, path string) ([]byte, error) {
	if data != "" {
		return base64.StdEncoding.DecodeString(strings.TrimSpace(data))
	}
	if path != "" {
		return os.ReadFile(path)
	}
	return nil, nil
}
