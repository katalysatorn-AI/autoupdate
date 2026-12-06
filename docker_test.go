package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestClientTalksToTheEngine(t *testing.T) {
	var seen []string
	var pullAuth, created string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/v1.44/containers/json":
			if !strings.Contains(r.URL.Query().Get("filters"), `"label":["autoupdate.enable"]`) {
				t.Errorf("filters = %s", r.URL.Query().Get("filters"))
			}
			w.Write([]byte(`[{"Id":"abc","Names":["/app"],"Labels":{"autoupdate.enable":"true"}}]`))
		case r.URL.Path == "/v1.44/images/create":
			pullAuth = r.Header.Get("X-Registry-Auth")
			if r.URL.Query().Get("fromImage") == "ghcr.io/x/broken" {
				w.Write([]byte(`{"status":"Pulling"}` + "\n" + `{"error":"denied: requested access to the resource is denied"}` + "\n"))
				return
			}
			w.Write([]byte(`{"status":"Pulling from x/app"}` + "\n" + `{"status":"Status: Image is up to date"}` + "\n"))
		case r.URL.Path == "/v1.44/containers/create":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			bs, _ := json.Marshal(b)
			created = r.URL.Query().Get("name") + " " + string(bs)
			w.WriteHeader(201)
			w.Write([]byte(`{"Id":"new1"}`))
		case r.URL.Path == "/v1.44/containers/gone/json":
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"No such container: gone"}`))
		case r.URL.Path == "/v1.44/containers/abc/stop":
			w.WriteHeader(304) // already stopped
		default:
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	os.WriteFile(dir+"/config.json", []byte(`{"auths":{"ghcr.io":{"auth":"`+base64.StdEncoding.EncodeToString([]byte("bot:s3cret"))+`"}}}`), 0o600)
	auth, err := LoadAuth(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient("tcp://"+strings.TrimPrefix(srv.URL, "http://"), auth)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	list, err := c.ListContainers(ctx, "autoupdate.enable")
	if err != nil || len(list) != 1 || list[0].Labels["autoupdate.enable"] != "true" {
		t.Fatalf("list %v %v", list, err)
	}
	if err := c.Pull(ctx, "ghcr.io/x/app:latest"); err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.URLEncoding.DecodeString(pullAuth)
	if !strings.Contains(string(raw), `"username":"bot"`) || !strings.Contains(string(raw), `"password":"s3cret"`) {
		t.Errorf("auth header = %s", raw)
	}
	if err := c.Pull(ctx, "ghcr.io/x/broken:latest"); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("pull error not reported: %v", err)
	}
	if err := c.Pull(ctx, "docker.io/library/nginx:1"); err != nil {
		t.Fatal(err)
	}
	if pullAuth != "" {
		t.Error("credentials sent to the wrong registry")
	}
	id, err := c.Create(ctx, "app", CreateBody{Config: map[string]any{"Image": "x:1"}, HostConfig: map[string]any{"NetworkMode": "n"}, EndpointsConfig: map[string]map[string]any{"n": {"Aliases": []string{"web"}}}})
	if err != nil || id != "new1" {
		t.Fatalf("create %s %v", id, err)
	}
	if !strings.Contains(created, `app {"HostConfig":{"NetworkMode":"n"},"Image":"x:1","NetworkingConfig":{"EndpointsConfig":{"n":{"Aliases":["web"]}}}}`) {
		t.Errorf("create body = %s", created)
	}
	if _, err := c.InspectContainer(ctx, "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404 = %v", err)
	}
	if err := c.Stop(ctx, "abc", 1); err != nil {
		t.Errorf("304 on stop: %v", err)
	}
}

func TestDockerHostSchemes(t *testing.T) {
	for _, ok := range []string{"unix:///var/run/docker.sock", "tcp://socket-proxy:2375", "http://localhost:2375"} {
		if _, err := NewClient(ok, nil); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if _, err := NewClient("ssh://host", nil); err == nil {
		t.Error("ssh accepted")
	}
}

func TestAuthMissingFileAndDockerHubKeys(t *testing.T) {
	a, err := LoadAuth(t.TempDir())
	if err != nil || a.Header("ghcr.io") != "" {
		t.Fatalf("%v %v", a, err)
	}
	dir := t.TempDir()
	os.WriteFile(dir+"/config.json", []byte(`{"auths":{"https://index.docker.io/v1/":{"username":"u","password":"p"}}}`), 0o600)
	a, _ = LoadAuth(dir)
	if a.Header("docker.io") == "" {
		t.Error("Docker Hub credentials not found")
	}
}
