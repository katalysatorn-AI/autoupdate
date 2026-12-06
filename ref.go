package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Ref is an image reference split into repository name and tag.
type Ref struct {
	Name string // e.g. ghcr.io/katalysatorn/workouts
	Tag  string // e.g. latest
}

func (r Ref) String() string { return r.Name + ":" + r.Tag }

// Registry is the registry host of the reference; Docker Hub for names
// without one.
func (r Ref) Registry() string {
	first, _, found := strings.Cut(r.Name, "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// ParseRef splits an image reference. References pinned to a digest or given
// as an image ID cannot be updated and are rejected.
func ParseRef(s string) (Ref, error) {
	if s == "" || strings.HasPrefix(s, "sha256:") {
		return Ref{}, fmt.Errorf("image %q is an ID, not a tag", s)
	}
	if strings.Contains(s, "@") {
		return Ref{}, fmt.Errorf("image %q is pinned to a digest", s)
	}
	name, tag := s, "latest"
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		name, tag = s[:i], s[i+1:]
	}
	return Ref{Name: name, Tag: tag}, nil
}

// Auth holds registry credentials from a Docker config.json.
type Auth struct {
	entries map[string]authEntry
}

type authEntry struct {
	Auth     string `json:"auth"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoadAuth reads <dir>/config.json. A missing file means no credentials:
// public images pull without them.
func LoadAuth(dir string) (*Auth, error) {
	a := &Auth{entries: map[string]authEntry{}}
	b, err := os.ReadFile(strings.TrimSuffix(dir, "/") + "/config.json")
	if os.IsNotExist(err) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Auths map[string]authEntry `json:"auths"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s/config.json: %w", dir, err)
	}
	for k, v := range cfg.Auths {
		a.entries[normalizeRegistry(k)] = v
	}
	return a, nil
}

func normalizeRegistry(k string) string {
	k = strings.TrimPrefix(strings.TrimPrefix(k, "https://"), "http://")
	k, _, _ = strings.Cut(k, "/")
	switch k {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com":
		return "docker.io"
	}
	return k
}

// Header is the X-Registry-Auth value for a registry, or "" without credentials.
func (a *Auth) Header(registry string) string {
	if a == nil {
		return ""
	}
	e, ok := a.entries[registry]
	if !ok {
		return ""
	}
	user, pass := e.Username, e.Password
	if e.Auth != "" {
		raw, err := base64.StdEncoding.DecodeString(e.Auth)
		if err != nil {
			return ""
		}
		user, pass, _ = strings.Cut(string(raw), ":")
	}
	b, _ := json.Marshal(map[string]string{"username": user, "password": pass, "serveraddress": registry})
	return base64.URLEncoding.EncodeToString(b)
}
