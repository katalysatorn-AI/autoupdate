# Configuration

All settings are environment variables on the autoupdate container.

| Variable | Default | Meaning |
|---|---|---|
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker Engine to use: `unix:///path` or `tcp://host:port` (the socket proxy) |
| `AUTOUPDATE_INTERVAL` | `5m` | Time between checks (Go duration: `30s`, `5m`, `1h`) |
| `AUTOUPDATE_LABEL` | `autoupdate.enable` | Label key that opts a container in |
| `AUTOUPDATE_CLEANUP` | `true` | Remove the replaced image after an update, when nothing else uses it |
| `AUTOUPDATE_HEALTH_TIMEOUT` | `2m` | How long a container with a health check has to become healthy |
| `AUTOUPDATE_SETTLE` | `10s` | How long a container without a health check must keep running to count as started |
| `AUTOUPDATE_DEBUG` | `false` | Also log containers that are up to date |
| `DOCKER_CONFIG` | `/config` | Folder holding `config.json` with registry credentials |

## Command line

- `-once`: check every labelled container once and exit. Exit code 1 if an update failed. Useful from cron or for testing.
- `-version`: print the version.

## Logs

autoupdate logs to stdout. An update looks like:

```
level=INFO msg="new image, recreating" container=app image=ghcr.io/example/app:latest from=0225d8659137 to=63498c8e4bd6
level=INFO msg=updated container=app image=ghcr.io/example/app:latest id=63498c8e4bd6
```

A failed one names the reason and says whether the old container was put back:

```
level=WARN msg="rolled back to the old container" container=app
level=ERROR msg="update failed" container=app err="new container exited with code 1"
```
