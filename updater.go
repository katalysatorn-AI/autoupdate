package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Updater pulls the image tag of every opted-in container and recreates the
// container when the tag points at a new image.
type Updater struct {
	Engine Engine
	// Label is the label key that opts a container in (value true, 1 or yes).
	Label string
	// Self is this container's hostname (its short ID); it is never updated.
	Self string
	// Cleanup removes the replaced image when nothing else uses it.
	Cleanup bool
	// Settle is how long a container without a health check must keep
	// running after a recreate to count as started.
	Settle time.Duration
	// HealthTimeout is how long to wait for a container with a health check
	// to become healthy.
	HealthTimeout time.Duration
	// Poll is how often to check the new container while waiting.
	Poll time.Duration
	Log  *slog.Logger
	// Notify, when set, is called after each update, rollback or failed
	// update. Errors are logged; they never stop an update.
	Notify func(context.Context, Event) error
}

// Result of one pass.
type Result struct {
	Checked, Updated, Failed int
}

func enabled(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

// RunOnce checks every running, opted-in container once.
func (u *Updater) RunOnce(ctx context.Context) (Result, error) {
	var res Result
	list, err := u.Engine.ListContainers(ctx, u.Label)
	if err != nil {
		return res, fmt.Errorf("list containers: %w", err)
	}
	for _, c := range list {
		if !enabled(c.Labels[u.Label]) {
			continue
		}
		res.Checked++
		updated, err := u.Update(ctx, c.ID)
		name := strings.TrimPrefix(firstOr(c.Names, c.ID), "/")
		switch {
		case err != nil:
			res.Failed++
			u.Log.Error("update failed", "container", name, "err", err)
		case updated:
			res.Updated++
		}
	}
	return res, nil
}

func firstOr(s []string, d string) string {
	if len(s) > 0 {
		return s[0]
	}
	return d
}

// Update checks one container and recreates it on a new image. It reports
// whether the container was replaced.
func (u *Updater) Update(ctx context.Context, id string) (bool, error) {
	c, err := u.Engine.InspectContainer(ctx, id)
	if err != nil {
		return false, err
	}
	name := strings.TrimPrefix(c.Name, "/")
	if u.Self != "" && strings.HasPrefix(c.ID, u.Self) {
		u.Log.Info("skipping self", "container", name)
		return false, nil
	}
	image, _ := c.Config["Image"].(string)
	ref, err := ParseRef(image)
	if err != nil {
		return false, err
	}
	// The old image's own settings, so they are not copied onto the new one.
	// Read them before pulling: with the containerd image store, an image
	// whose tag moves to a new pull is gone at once.
	var oldDefaults map[string]any
	if old, err := u.Engine.InspectImage(ctx, c.Image); err == nil {
		oldDefaults = old.Config
	} else {
		u.Log.Debug("old image not found; keeping its settings", "image", short(c.Image), "err", err)
	}
	if err := u.Engine.Pull(ctx, ref.String()); err != nil {
		return false, err
	}
	latest, err := u.Engine.InspectImage(ctx, ref.String())
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", ref, err)
	}
	if latest.ID == c.Image {
		u.Log.Debug("up to date", "container", name, "image", ref.String())
		return false, nil
	}

	u.Log.Info("new image, recreating", "container", name, "image", ref.String(), "from", short(c.Image), "to", short(latest.ID))
	body := CreateBody{
		Config:          containerConfig(c, ref.String(), oldDefaults),
		HostConfig:      c.HostConfig,
		EndpointsConfig: endpoints(c),
	}
	if rolledBack, err := u.replace(ctx, c, name, body); err != nil {
		kind := EventFailed
		if rolledBack {
			kind = EventRolledBack
		}
		u.notify(ctx, newEvent(kind, name, ref.String(), c.Image, latest.ID, err))
		return false, err
	}
	u.Log.Info("updated", "container", name, "image", ref.String(), "id", short(latest.ID))
	if u.Cleanup {
		if err := u.Engine.RemoveImage(ctx, c.Image); err != nil {
			u.Log.Debug("old image kept", "image", short(c.Image), "err", err)
		}
	}
	u.notify(ctx, newEvent(EventUpdated, name, ref.String(), c.Image, latest.ID, nil))
	return true, nil
}

// replace stops the container, starts a new one in its place, and puts the
// old one back if the new one does not come up. rolledBack reports that the
// old container is running again after a failed replace.
func (u *Updater) replace(ctx context.Context, c *ContainerJSON, name string, body CreateBody) (rolledBack bool, err error) {
	oldName := name + "-autoupdate-old"
	if err := u.Engine.Stop(ctx, c.ID, stopTimeout(c.Config)); err != nil {
		return false, fmt.Errorf("stop: %w", err)
	}
	if err := u.Engine.Rename(ctx, c.ID, oldName); err != nil {
		rerr := u.restart(ctx, c.ID)
		return rerr == nil, errors.Join(fmt.Errorf("rename: %w", err), rerr)
	}
	rollback := func(cause error, newID string) (bool, error) {
		if newID != "" {
			if err := u.Engine.Remove(ctx, newID); err != nil {
				cause = errors.Join(cause, fmt.Errorf("remove new container: %w", err))
			}
		}
		if err := u.Engine.Rename(ctx, c.ID, name); err != nil {
			return false, errors.Join(cause, fmt.Errorf("rollback rename: %w", err))
		}
		if err := u.restart(ctx, c.ID); err != nil {
			return false, errors.Join(cause, err)
		}
		u.Log.Warn("rolled back to the old container", "container", name)
		return true, cause
	}
	newID, err := u.Engine.Create(ctx, name, body)
	if err != nil {
		return rollback(fmt.Errorf("create: %w", err), "")
	}
	if err := u.Engine.Start(ctx, newID); err != nil {
		return rollback(fmt.Errorf("start: %w", err), newID)
	}
	if err := u.waitStarted(ctx, newID); err != nil {
		return rollback(err, newID)
	}
	if err := u.Engine.Remove(ctx, c.ID); err != nil {
		u.Log.Warn("could not remove the old container", "container", oldName, "err", err)
	}
	return false, nil
}

// notify sends e to Notify, if set, and logs a failure to send.
func (u *Updater) notify(ctx context.Context, e Event) {
	if u.Notify == nil {
		return
	}
	if err := u.Notify(ctx, e); err != nil {
		u.Log.Warn("notification not sent", "container", e.Container, "event", e.Event, "err", err)
	}
}

func (u *Updater) restart(ctx context.Context, id string) error {
	if err := u.Engine.Start(ctx, id); err != nil {
		return fmt.Errorf("restart old container: %w", err)
	}
	return nil
}

// waitStarted waits until the new container is healthy (with a health check)
// or has kept running for the settle time (without one).
func (u *Updater) waitStarted(ctx context.Context, id string) error {
	start := time.Now()
	for {
		c, err := u.Engine.InspectContainer(ctx, id)
		if err != nil {
			return fmt.Errorf("inspect new container: %w", err)
		}
		if !c.State.Running {
			return fmt.Errorf("new container exited with code %d", c.State.ExitCode)
		}
		elapsed := time.Since(start)
		if c.State.Health != nil && c.State.Health.Status != "" && c.State.Health.Status != "none" {
			switch c.State.Health.Status {
			case "healthy":
				return nil
			case "unhealthy":
				return errors.New("new container is unhealthy")
			}
			if elapsed >= u.HealthTimeout {
				return fmt.Errorf("new container not healthy after %s", u.HealthTimeout)
			}
		} else if elapsed >= u.Settle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(u.Poll):
		}
	}
}

func stopTimeout(cfg map[string]any) int {
	if v, ok := cfg["StopTimeout"].(float64); ok && v > 0 {
		return int(v)
	}
	return 10
}

func short(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// containerConfig is the container's config for the new image: the same
// settings, minus what came from the old image (so the new image's defaults
// apply), and minus the generated hostname.
func containerConfig(c *ContainerJSON, image string, imageDefaults map[string]any) map[string]any {
	cfg := make(map[string]any, len(c.Config))
	for k, v := range c.Config {
		cfg[k] = v
	}
	cfg["Image"] = image
	if h, _ := cfg["Hostname"].(string); h != "" && strings.HasPrefix(c.ID, h) {
		delete(cfg, "Hostname")
	}
	if imageDefaults == nil {
		return cfg
	}
	for _, k := range []string{"Cmd", "Entrypoint", "WorkingDir", "User", "StopSignal", "Healthcheck", "Shell", "OnBuild"} {
		if v, ok := cfg[k]; ok && reflect.DeepEqual(v, imageDefaults[k]) {
			delete(cfg, k)
		}
	}
	if env, ok := cfg["Env"].([]any); ok {
		imgEnv, _ := imageDefaults["Env"].([]any)
		cfg["Env"] = slices.DeleteFunc(slices.Clone(env), func(e any) bool { return slices.Contains(imgEnv, e) })
	}
	for _, k := range []string{"Labels", "ExposedPorts", "Volumes"} {
		own, ok := cfg[k].(map[string]any)
		img, _ := imageDefaults[k].(map[string]any)
		if !ok || img == nil {
			continue
		}
		out := map[string]any{}
		for key, v := range own {
			if iv, inImage := img[key]; !inImage || (k == "Labels" && !reflect.DeepEqual(iv, v)) {
				out[key] = v
			}
		}
		cfg[k] = out
	}
	return cfg
}

// endpoints is the container's network settings to recreate it with: the
// same networks, aliases, static IPs and links, without the addresses Docker
// assigned at runtime.
func endpoints(c *ContainerJSON) map[string]map[string]any {
	mode, _ := c.HostConfig["NetworkMode"].(string)
	if mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:") {
		return nil
	}
	out := map[string]map[string]any{}
	for net, ep := range c.NetworkSettings.Networks {
		e := map[string]any{}
		for _, k := range []string{"IPAMConfig", "Links", "DriverOpts"} {
			if v, ok := ep[k]; ok && v != nil {
				e[k] = v
			}
		}
		if aliases, ok := ep["Aliases"].([]any); ok {
			keep := []any{}
			for _, a := range aliases {
				if s, _ := a.(string); s != "" && !strings.HasPrefix(c.ID, s) {
					keep = append(keep, a)
				}
			}
			if len(keep) > 0 {
				e["Aliases"] = keep
			}
		}
		out[net] = e
	}
	return out
}
