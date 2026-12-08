package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeEngine is an in-memory Docker: containers, local images by tag, and a
// registry the updater pulls from.
type fakeEngine struct {
	containers map[string]*ContainerJSON // by ID
	images     map[string]*ImageJSON     // by ID
	local      map[string]string         // tag -> image ID
	registry   map[string]string         // tag -> image ID
	created    []CreateBody
	calls      []string
	nextID     int
	failStart  bool   // new containers fail to start
	exitAfter  bool   // new containers exit right after starting
	health     string // health status new containers report
	pullErr    map[string]error
	failUndo   bool // renaming a container back to its own name fails
}

func newFake() *fakeEngine {
	return &fakeEngine{containers: map[string]*ContainerJSON{}, images: map[string]*ImageJSON{}, local: map[string]string{}, registry: map[string]string{}, pullErr: map[string]error{}}
}

func (f *fakeEngine) addImage(id string, cfg map[string]any) {
	f.images[id] = &ImageJSON{ID: id, Config: cfg}
}

func (f *fakeEngine) run(id, name, image string, labels map[string]string, cfg map[string]any) {
	c := &ContainerJSON{ID: id, Name: "/" + name, Image: f.local[image], Config: map[string]any{"Image": image}, HostConfig: map[string]any{"NetworkMode": "app_default"}}
	for k, v := range cfg {
		c.Config[k] = v
	}
	l := map[string]any{}
	for k, v := range labels {
		l[k] = v
	}
	c.Config["Labels"] = l
	c.State.Running = true
	c.NetworkSettings.Networks = map[string]map[string]any{"app_default": {"Aliases": []any{"web", id[:12]}, "IPAddress": "172.18.0.5", "NetworkID": "n1"}}
	f.containers[id] = c
}

func (f *fakeEngine) ListContainers(_ context.Context, label string) ([]ContainerSummary, error) {
	var out []ContainerSummary
	for _, c := range f.containers {
		labels := map[string]string{}
		for k, v := range c.Config["Labels"].(map[string]any) {
			labels[k] = v.(string)
		}
		if _, ok := labels[label]; (ok || label == "") && c.State.Running {
			out = append(out, ContainerSummary{ID: c.ID, Names: []string{c.Name}, Labels: labels})
		}
	}
	slices.SortFunc(out, func(a, b ContainerSummary) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (f *fakeEngine) InspectContainer(_ context.Context, id string) (*ContainerJSON, error) {
	c, ok := f.containers[id]
	if !ok {
		return nil, ErrNotFound
	}
	return c, nil
}

func (f *fakeEngine) InspectImage(_ context.Context, ref string) (*ImageJSON, error) {
	if id, ok := f.local[ref]; ok {
		ref = id
	}
	img, ok := f.images[ref]
	if !ok {
		return nil, ErrNotFound
	}
	return img, nil
}

func (f *fakeEngine) Pull(_ context.Context, ref string) error {
	f.calls = append(f.calls, "pull "+ref)
	if err := f.pullErr[ref]; err != nil {
		return err
	}
	id, ok := f.registry[ref]
	if !ok {
		return fmt.Errorf("pull %s: manifest unknown", ref)
	}
	// Like the containerd image store: the image the tag pointed at is gone
	// once the tag moves (so the updater must read it before pulling).
	if old := f.local[ref]; old != "" && old != id {
		delete(f.images, old)
	}
	f.local[ref] = id
	return nil
}

func (f *fakeEngine) Stop(_ context.Context, id string, _ int) error {
	f.calls = append(f.calls, "stop "+id)
	f.containers[id].State.Running = false
	return nil
}

func (f *fakeEngine) Rename(_ context.Context, id, name string) error {
	f.calls = append(f.calls, "rename "+id+" "+name)
	if f.failUndo && !strings.HasSuffix(name, "-autoupdate-old") {
		return errors.New("rename refused")
	}
	for _, c := range f.containers {
		if c.Name == "/"+name && c.ID != id {
			return errors.New("name in use")
		}
	}
	f.containers[id].Name = "/" + name
	return nil
}

func (f *fakeEngine) Create(_ context.Context, name string, body CreateBody) (string, error) {
	for _, c := range f.containers {
		if c.Name == "/"+name {
			return "", errors.New("name in use")
		}
	}
	f.nextID++
	id := fmt.Sprintf("new%09d%s", f.nextID, strings.Repeat("0", 52))
	f.calls = append(f.calls, "create "+name)
	f.created = append(f.created, body)
	img := body.Config["Image"].(string)
	f.containers[id] = &ContainerJSON{ID: id, Name: "/" + name, Image: f.local[img], Config: body.Config, HostConfig: body.HostConfig}
	return id, nil
}

func (f *fakeEngine) Start(_ context.Context, id string) error {
	f.calls = append(f.calls, "start "+id)
	c := f.containers[id]
	if strings.HasPrefix(id, "new") {
		if f.failStart {
			return errors.New("port is already allocated")
		}
		if f.exitAfter {
			c.State.ExitCode = 1
			return nil
		}
		if f.health != "" {
			c.State.Health = &Health{Status: f.health}
		}
	}
	c.State.Running = true
	return nil
}

func (f *fakeEngine) Remove(_ context.Context, id string) error {
	f.calls = append(f.calls, "remove "+id)
	delete(f.containers, id)
	return nil
}

func (f *fakeEngine) RemoveImage(_ context.Context, id string) error {
	f.calls = append(f.calls, "rmi "+id)
	for _, c := range f.containers {
		if c.Image == id {
			return errors.New("image is in use")
		}
	}
	delete(f.images, id)
	return nil
}

func (f *fakeEngine) byName(name string) *ContainerJSON {
	for _, c := range f.containers {
		if c.Name == "/"+name {
			return c
		}
	}
	return nil
}

const (
	appID   = "aaaaaaaaaaaa0000000000000000000000000000000000000000000000000000"
	otherID = "bbbbbbbbbbbb0000000000000000000000000000000000000000000000000000"
	ref     = "ghcr.io/example/app:latest"
)

func updater(f *fakeEngine) *Updater {
	return &Updater{Engine: f, Label: "autoupdate.enable", Cleanup: true, Settle: 0, HealthTimeout: 50 * time.Millisecond, Poll: time.Millisecond,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// setup: app runs image sha256:old; the registry has sha256:new.
func setup() *fakeEngine {
	f := newFake()
	f.addImage("sha256:old", map[string]any{"Env": []any{"PATH=/usr/bin", "APP_VERSION=1"}, "Cmd": []any{"serve"}, "Labels": map[string]any{"org.opencontainers.image.version": "1.0.0"}, "ExposedPorts": map[string]any{"8080/tcp": map[string]any{}}})
	f.addImage("sha256:new", map[string]any{"Env": []any{"PATH=/usr/bin", "APP_VERSION=2"}, "Cmd": []any{"serve", "--v2"}})
	f.local[ref] = "sha256:old"
	f.registry[ref] = "sha256:new"
	f.run(appID, "app", ref, map[string]string{"autoupdate.enable": "true", "com.docker.compose.service": "app", "org.opencontainers.image.version": "1.0.0"},
		map[string]any{
			"Env":          []any{"PATH=/usr/bin", "APP_VERSION=1", "DATABASE_URL=sqlite:///data/app.db"},
			"Cmd":          []any{"serve"},
			"Hostname":     appID[:12],
			"ExposedPorts": map[string]any{"8080/tcp": map[string]any{}, "9090/tcp": map[string]any{}},
			"StopTimeout":  float64(30),
		})
	return f
}

func TestRecreatesOnNewImageKeepingSettings(t *testing.T) {
	f := setup()
	res, err := updater(f).RunOnce(context.Background())
	if err != nil || res != (Result{Checked: 1, Updated: 1}) {
		t.Fatalf("res %+v err %v", res, err)
	}
	app := f.byName("app")
	if app == nil || app.ID == appID || app.Image != "sha256:new" || !app.State.Running {
		t.Fatalf("app not replaced: %+v", app)
	}
	if f.containers[appID] != nil || f.byName("app-autoupdate-old") != nil {
		t.Fatal("old container not removed")
	}
	if !slices.Contains(f.calls, "rmi sha256:old") {
		t.Fatal("old image not cleaned up")
	}
	body := f.created[0]
	cfg := body.Config
	// The user's own settings stay; the old image's defaults go, so the new image's apply.
	if got := cfg["Env"]; !reflect.DeepEqual(got, []any{"DATABASE_URL=sqlite:///data/app.db"}) {
		t.Errorf("Env = %v", got)
	}
	if _, ok := cfg["Cmd"]; ok {
		t.Errorf("Cmd copied from old image: %v", cfg["Cmd"])
	}
	if _, ok := cfg["Hostname"]; ok {
		t.Error("generated hostname copied")
	}
	if got := cfg["ExposedPorts"]; !reflect.DeepEqual(got, map[string]any{"9090/tcp": map[string]any{}}) {
		t.Errorf("ExposedPorts = %v", got)
	}
	labels := cfg["Labels"].(map[string]any)
	if labels["com.docker.compose.service"] != "app" || labels["autoupdate.enable"] != "true" {
		t.Errorf("container labels lost: %v", labels)
	}
	if _, ok := labels["org.opencontainers.image.version"]; ok {
		t.Error("old image label pinned")
	}
	if cfg["Image"] != ref || cfg["StopTimeout"] != float64(30) {
		t.Errorf("Image %v StopTimeout %v", cfg["Image"], cfg["StopTimeout"])
	}
	// Same network and user alias; runtime address and ID alias dropped.
	ep := body.EndpointsConfig["app_default"]
	if !reflect.DeepEqual(ep, map[string]any{"Aliases": []any{"web"}}) {
		t.Errorf("endpoint = %v", ep)
	}
	if body.HostConfig["NetworkMode"] != "app_default" {
		t.Errorf("HostConfig = %v", body.HostConfig)
	}

	// A second pass finds nothing new.
	res, _ = updater(f).RunOnce(context.Background())
	if res != (Result{Checked: 1}) {
		t.Fatalf("second pass %+v", res)
	}
}

func TestOnlyLabelledContainersAreChecked(t *testing.T) {
	f := setup()
	f.run(otherID, "db", ref, map[string]string{"autoupdate.enable": "false"}, nil)
	f.run("cccccccccccc0000000000000000000000000000000000000000000000000000", "proxy", ref, map[string]string{}, nil)
	res, _ := updater(f).RunOnce(context.Background())
	if res.Checked != 1 || f.containers[otherID].Image != "sha256:old" {
		t.Fatalf("res %+v", res)
	}
}

func TestUpToDateDoesNothing(t *testing.T) {
	f := setup()
	f.registry[ref] = "sha256:old"
	res, _ := updater(f).RunOnce(context.Background())
	if res != (Result{Checked: 1}) || len(f.created) != 0 || slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "stop") }) {
		t.Fatalf("res %+v calls %v", res, f.calls)
	}
}

func assertRolledBack(t *testing.T, f *fakeEngine, res Result) {
	t.Helper()
	if res != (Result{Checked: 1, Failed: 1}) {
		t.Fatalf("res %+v", res)
	}
	app := f.byName("app")
	if app == nil || app.ID != appID || !app.State.Running || app.Image != "sha256:old" {
		t.Fatalf("old container not back: %+v (calls %v)", app, f.calls)
	}
	if len(f.containers) != 1 {
		t.Fatalf("new container left behind: %d containers", len(f.containers))
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "rmi") }) {
		t.Fatal("old image removed after a rollback")
	}
}

func TestRollsBackWhenStartFails(t *testing.T) {
	f := setup()
	f.failStart = true
	res, _ := updater(f).RunOnce(context.Background())
	assertRolledBack(t, f, res)
}

func TestRollsBackWhenNewContainerExits(t *testing.T) {
	f := setup()
	f.exitAfter = true
	res, _ := updater(f).RunOnce(context.Background())
	assertRolledBack(t, f, res)
}

func TestRollsBackWhenUnhealthy(t *testing.T) {
	for _, status := range []string{"unhealthy", "starting"} { // starting: times out
		t.Run(status, func(t *testing.T) {
			f := setup()
			f.health = status
			res, _ := updater(f).RunOnce(context.Background())
			assertRolledBack(t, f, res)
		})
	}
}

func TestWaitsForHealthy(t *testing.T) {
	f := setup()
	f.health = "healthy"
	res, _ := updater(f).RunOnce(context.Background())
	if res.Updated != 1 {
		t.Fatalf("res %+v", res)
	}
}

func TestSkipsSelfPinnedAndFailedPulls(t *testing.T) {
	f := setup()
	u := updater(f)
	u.Self = appID[:12]
	res, _ := u.RunOnce(context.Background())
	if res != (Result{Checked: 1}) || len(f.created) != 0 {
		t.Fatalf("self updated: %+v", res)
	}

	f = setup()
	f.containers[appID].Config["Image"] = "ghcr.io/example/app@sha256:abc"
	res, _ = updater(f).RunOnce(context.Background())
	if res.Failed != 1 || len(f.created) != 0 {
		t.Fatalf("digest-pinned: %+v", res)
	}

	// A failed pull is reported and the other containers are still checked.
	f = setup()
	f.run(otherID, "worker", "ghcr.io/example/worker:1", map[string]string{"autoupdate.enable": "yes"}, nil)
	f.registry["ghcr.io/example/worker:1"] = "sha256:w2"
	f.addImage("sha256:w2", map[string]any{})
	f.pullErr[ref] = errors.New("unauthorized")
	res, _ = updater(f).RunOnce(context.Background())
	if res != (Result{Checked: 2, Updated: 1, Failed: 1}) || f.byName("worker").Image != "sha256:w2" {
		t.Fatalf("res %+v", res)
	}
}

func TestHostNetworkHasNoEndpoints(t *testing.T) {
	c := &ContainerJSON{ID: appID, HostConfig: map[string]any{"NetworkMode": "host"}}
	if endpoints(c) != nil {
		t.Fatal("host network got endpoints")
	}
	c.HostConfig["NetworkMode"] = "container:vpn"
	if endpoints(c) != nil {
		t.Fatal("container network got endpoints")
	}
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]Ref{
		"nginx":                        {"nginx", "latest"},
		"ghcr.io/katalysatorn/app:1.2": {"ghcr.io/katalysatorn/app", "1.2"},
		"localhost:5000/demo":          {"localhost:5000/demo", "latest"},
		"localhost:5000/demo:edge":     {"localhost:5000/demo", "edge"},
	} {
		got, err := ParseRef(in)
		if err != nil || got != want {
			t.Errorf("ParseRef(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "sha256:abc", "nginx@sha256:abc"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("ParseRef(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{"nginx": "docker.io", "user/app": "docker.io", "ghcr.io/a/b": "ghcr.io", "localhost:5000/x": "localhost:5000", "localhost/x": "localhost"} {
		r, _ := ParseRef(in)
		if r.Registry() != want {
			t.Errorf("%s registry = %s", in, r.Registry())
		}
	}
}

// recorder collects the events an Updater sends.
func recorder(u *Updater, sendErr error) *[]Event {
	var got []Event
	u.Notify = func(_ context.Context, e Event) error { got = append(got, e); return sendErr }
	return &got
}

func TestNotifies(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeEngine)
		want  string
	}{
		{"updated", func(*fakeEngine) {}, EventUpdated},
		{"rolled back", func(f *fakeEngine) { f.failStart = true }, EventRolledBack},
		{"failed", func(f *fakeEngine) { f.failStart = true; f.failUndo = true }, EventFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setup()
			tc.setup(f)
			u := updater(f)
			got := recorder(u, nil)
			u.RunOnce(context.Background())
			if len(*got) != 1 {
				t.Fatalf("want 1 event, got %+v", *got)
			}
			e := (*got)[0]
			if e.Event != tc.want || e.Container != "app" || e.Image != ref || e.From != "old" || e.To != "new" || e.Text == "" {
				t.Fatalf("event %+v", e)
			}
			if (tc.want == EventUpdated) != (e.Error == "") {
				t.Fatalf("error field %q for %s", e.Error, tc.want)
			}
		})
	}
}

func TestNoNotificationWhenNothingChanges(t *testing.T) {
	f := setup()
	f.registry[ref] = "sha256:old"
	u := updater(f)
	got := recorder(u, nil)
	u.RunOnce(context.Background())
	if len(*got) != 0 {
		t.Fatalf("unexpected events %+v", *got)
	}
}

func TestNotifyErrorDoesNotFailUpdate(t *testing.T) {
	f := setup()
	u := updater(f)
	recorder(u, errors.New("down"))
	res, err := u.RunOnce(context.Background())
	if err != nil || res.Updated != 1 || res.Failed != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
}

// sidecar adds a running container in another one's network namespace.
func sidecar(f *fakeEngine, id, name, mode string, labels map[string]string) {
	f.local["ghcr.io/example/vpn-client:latest"] = "sha256:side"
	f.addImage("sha256:side", map[string]any{})
	f.run(id, name, "ghcr.io/example/vpn-client:latest", labels, map[string]any{"Hostname": appID[:12], "Env": []any{"KEEP=1"}})
	f.containers[id].HostConfig = map[string]any{"NetworkMode": mode, "Binds": []any{"/srv/side:/data"}}
	f.containers[id].NetworkSettings.Networks = nil
}

func TestRecreatesContainersSharingTheNetwork(t *testing.T) {
	const byID, byName, plain = "c1c1c1c1c1c1" + "0000000000000000000000000000000000000000000000000000", "c2c2c2c2c2c2" + "0000000000000000000000000000000000000000000000000000", "c3c3c3c3c3c3" + "0000000000000000000000000000000000000000000000000000"
	f := setup()
	sidecar(f, byID, "by-id", "container:"+appID, nil)
	sidecar(f, byName, "by-name", "container:app", nil)
	sidecar(f, plain, "plain", "app_default", nil)
	u := updater(f)
	events := recorder(u, nil)
	res, err := u.RunOnce(context.Background())
	if err != nil || res != (Result{Checked: 1, Updated: 1}) {
		t.Fatalf("res %+v err %v", res, err)
	}
	app := f.byName("app")
	for name, want := range map[string]string{"by-id": "container:" + app.ID, "by-name": "container:app"} {
		c := f.byName(name)
		if c == nil || c.ID == byID || c.ID == byName || !c.State.Running {
			t.Fatalf("%s not recreated: %+v", name, c)
		}
		if got := c.HostConfig["NetworkMode"]; got != want {
			t.Errorf("%s NetworkMode = %v, want %s", name, got, want)
		}
		if _, ok := c.Config["Hostname"]; ok {
			t.Errorf("%s keeps Hostname, which Docker refuses with a shared network", name)
		}
		if !reflect.DeepEqual(c.Config["Env"], []any{"KEEP=1"}) || c.Config["Image"] != "ghcr.io/example/vpn-client:latest" || c.HostConfig["Binds"] == nil {
			t.Errorf("%s lost settings: %+v %+v", name, c.Config, c.HostConfig)
		}
	}
	if f.containers[byID] != nil || f.containers[byName] != nil {
		t.Fatal("old dependants left behind")
	}
	if f.containers[plain] == nil {
		t.Fatal("a container with its own network was recreated")
	}
	if slices.Contains(f.calls, "pull ghcr.io/example/vpn-client:latest") {
		t.Fatal("dependants keep their image; they are not pulled")
	}
	var kinds []string
	for _, e := range *events {
		kinds = append(kinds, e.Event+" "+e.Container)
	}
	slices.Sort(kinds)
	if want := []string{"recreated by-id", "recreated by-name", "updated app"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("events %v, want %v", kinds, want)
	}
}

func TestLabelledDependantReplacedEarlierInThePassIsNotAFailure(t *testing.T) {
	// The sidecar sorts after app, so the pass reaches it after it was
	// recreated for app.
	const side = "ffffffffffff0000000000000000000000000000000000000000000000000000"
	f := setup()
	sidecar(f, side, "side", "container:"+appID, map[string]string{"autoupdate.enable": "true"})
	f.registry["ghcr.io/example/vpn-client:latest"] = "sha256:side"
	res, err := updater(f).RunOnce(context.Background())
	if err != nil || res.Failed != 0 || res.Updated != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestNoDependantsWhenUpdateRollsBack(t *testing.T) {
	const side = "c1c1c1c1c1c10000000000000000000000000000000000000000000000000000"
	f := setup()
	f.failStart = true
	sidecar(f, side, "side", "container:"+appID, nil)
	updater(f).RunOnce(context.Background())
	if f.containers[side] == nil {
		t.Fatal("dependant recreated although the update rolled back")
	}
}

func TestJoins(t *testing.T) {
	d := func(mode string) *ContainerJSON {
		return &ContainerJSON{ID: "dd", HostConfig: map[string]any{"NetworkMode": mode}}
	}
	for mode, want := range map[string]bool{
		"container:app": true, "container:/app": true, "container:" + appID: true, "container:" + appID[:12]: true,
		"container:other": false, "container:" + otherID: false, "app_default": false, "host": false, "": false,
	} {
		if got := joins(d(mode), appID, "app"); got != want {
			t.Errorf("joins(%q) = %v, want %v", mode, got, want)
		}
	}
}
