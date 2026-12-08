// autoupdate keeps opted-in Docker containers on the latest image of their
// tag: it pulls each labelled container's image tag on an interval and, when
// the tag points at a new image, recreates the container with the same
// settings, rolling back if the new container does not start.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok && v != "" {
		return v
	}
	return def
}

func envDuration(name, def string) (time.Duration, error) {
	d, err := time.ParseDuration(env(name, def))
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration such as 5m: %q", name, env(name, def))
	}
	return d, nil
}

func envBool(name string, def bool) (bool, error) {
	v, ok := os.LookupEnv(name)
	if !ok || v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %q", name, v)
	}
	return b, nil
}

func main() {
	once := flag.Bool("once", false, "check once and exit (exit code 1 if an update failed)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if err := run(*once); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(once bool) error {
	level := slog.LevelInfo
	if d, _ := envBool("AUTOUPDATE_DEBUG", false); d {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	interval, err := envDuration("AUTOUPDATE_INTERVAL", "5m")
	if err != nil {
		return err
	}
	healthTimeout, err := envDuration("AUTOUPDATE_HEALTH_TIMEOUT", "2m")
	if err != nil {
		return err
	}
	settle, err := envDuration("AUTOUPDATE_SETTLE", "10s")
	if err != nil {
		return err
	}
	cleanup, err := envBool("AUTOUPDATE_CLEANUP", true)
	if err != nil {
		return err
	}
	auth, err := LoadAuth(env("DOCKER_CONFIG", "/config"))
	if err != nil {
		return err
	}
	client, err := NewClient(env("DOCKER_HOST", "unix:///var/run/docker.sock"), auth)
	if err != nil {
		return err
	}
	self, _ := os.Hostname()
	u := &Updater{
		Engine:        client,
		Label:         env("AUTOUPDATE_LABEL", "autoupdate.enable"),
		Self:          self,
		Cleanup:       cleanup,
		Settle:        settle,
		HealthTimeout: healthTimeout,
		Poll:          2 * time.Second,
		Log:           log,
	}
	if url := env("AUTOUPDATE_WEBHOOK_URL", ""); url != "" {
		u.Notify = Webhook{URL: url}.Send
	}

	// Updates run on their own context: a stop signal ends the loop after
	// the current pass instead of leaving a container half replaced.
	work := context.Background()
	if once {
		res, err := u.RunOnce(work)
		if err != nil {
			return err
		}
		log.Info("done", "checked", res.Checked, "updated", res.Updated, "failed", res.Failed)
		if res.Failed > 0 {
			return fmt.Errorf("%d update(s) failed", res.Failed)
		}
		return nil
	}

	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	log.Info("autoupdate started", "version", version, "interval", interval, "label", u.Label+"=true", "webhook", u.Notify != nil)
	for {
		res, err := u.RunOnce(work)
		if err != nil {
			log.Error("check failed", "err", err)
		} else if res.Updated > 0 || res.Failed > 0 {
			log.Info("checked", "containers", res.Checked, "updated", res.Updated, "failed", res.Failed)
		} else {
			log.Debug("checked", "containers", res.Checked)
		}
		select {
		case <-stop.Done():
			log.Info("stopping")
			return nil
		case <-time.After(interval):
		}
	}
}
