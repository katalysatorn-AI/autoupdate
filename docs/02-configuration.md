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
| `AUTOUPDATE_WEBHOOK_URL` | (none) | POST a JSON message here after each update, rollback or failed update; see [Notifications](#notifications) |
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

## Notifications

Set `AUTOUPDATE_WEBHOOK_URL` to get a message when autoupdate changes a container. It sends one `POST` with a JSON body per event:

```json
{
  "event": "rolled_back",
  "container": "app",
  "image": "ghcr.io/example/app:latest",
  "from": "0225d8659137",
  "to": "63498c8e4bd6",
  "error": "new container exited with code 1",
  "time": "2026-12-08T02:28:38Z",
  "text": "autoupdate: updating app to ghcr.io/example/app:latest (63498c8e4bd6) failed, the old container runs again: new container exited with code 1"
}
```

- `event` is `updated` (the new container runs), `rolled_back` (the new container did not come up; the old one runs again) or `failed` (the old container could not be brought back: check it). `recreated` means a container that shares an updated container's network was recreated on its own image to join the new one; see [containers that share a network](03-how-it-works.md#containers-that-share-a-network).
- `from` and `to` are the old and new image IDs. `error` is left out for `updated`.
- `text` is a one-line summary. Slack- and Mattermost-style incoming webhooks show it as the message, so their URL works as-is. Other services may need a small relay.

Nothing is sent when a container is already up to date. A failed send is logged as a warning and never stops an update. The URL is not logged, so it can hold a token.

