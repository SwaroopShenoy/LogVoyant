package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const maxEntries = 2000

type fileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

// handleFiles lists a directory for the kubeconfig picker. It returns names
// only, never file contents. A browser's own file dialog cannot be used because
// it does not reveal the path, and kubeconfigs may refer to files next to them.
func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	home, _ := os.UserHomeDir()
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = home
		s.mu.RLock()
		paths := filepath.SplitList(s.prefs.Kubeconfig)
		s.mu.RUnlock()
		if len(paths) > 0 {
			if current, err := filepath.Abs(paths[0]); err == nil {
				if info, err := os.Stat(filepath.Dir(current)); err == nil && info.IsDir() {
					dir = filepath.Dir(current)
				}
			}
		}
	}
	if !filepath.IsAbs(dir) {
		fail(w, http.StatusBadRequest, errors.New("dir must be an absolute path"))
		return
	}
	dir = filepath.Clean(dir)
	found, err := os.ReadDir(dir)
	if err != nil && len(found) == 0 {
		fail(w, http.StatusBadRequest, err)
		return
	}

	entries := []fileEntry{}
	for _, e := range found {
		entry := fileEntry{Name: e.Name(), Path: filepath.Join(dir, e.Name()), Dir: e.IsDir()}
		if e.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(entry.Path)
			if err != nil {
				continue
			}
			entry.Dir = info.IsDir()
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	respond(w, http.StatusOK, map[string]any{
		"dir": dir, "parent": parent, "home": home, "drives": drives(),
		"entries": entries[:min(len(entries), maxEntries)],
	})
}

// drives lists the Windows drive roots, which have no common parent.
func drives() []string {
	out := []string{}
	if runtime.GOOS != "windows" {
		return out
	}
	for letter := 'C'; letter <= 'Z'; letter++ {
		root := string(letter) + `:\`
		if _, err := os.Stat(root); err == nil {
			out = append(out, root)
		}
	}
	return out
}
