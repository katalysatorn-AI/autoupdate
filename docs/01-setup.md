# Setup

autoupdate runs as its own container. It needs the Docker Engine API; the recommended setup gives it that through a [socket proxy](https://github.com/Tecnativa/docker-socket-proxy), so only the proxy mounts `/var/run/docker.sock`, and only the calls autoupdate needs are allowed.

## Run it

Save [`compose.example.yml`](../compose.example.yml) in its own folder (for example `autoupdate/compose.yml`) and start it:

```sh
docker compose up -d
docker compose logs -f autoupdate
```

The proxy allows containers and images (`CONTAINERS=1`, `IMAGES=1`), write calls (`POST=1`) and starting and stopping (`ALLOW_START=1`, `ALLOW_STOP=1`). It sits on an internal network, so nothing else can reach it.

Docker Engine 25 or newer is needed (API 1.44).

### Without a proxy

Mount the socket into autoupdate and run it as root:

```yaml
services:
  autoupdate:
    image: ghcr.io/katalysatorn-ai/autoupdate:latest
    restart: unless-stopped
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
```

Anything with the Docker socket can control the host, so prefer the proxy.

## Opt containers in

Add the label to each service that should follow its tag:

```yaml
services:
  app:
    image: ghcr.io/example/app:latest
    labels:
      autoupdate.enable: "true"
```

Then `docker compose up -d` once so the container gets the label. `true`, `1`, `yes` and `on` opt in; anything else (or no label) leaves the container alone.

The tag decides what "latest" means: `:latest` follows every release, `:1.4` follows patch releases of 1.4, `:1.4.2` never changes. Images pinned to a digest (`app@sha256:...`) can't be updated and are reported as errors.

Don't label the socket proxy: autoupdate talks through it, so recreating it would cut the update off halfway. autoupdate never updates itself; update it with `docker compose pull && docker compose up -d`.

## Private registries

Public images need nothing. For private ones, give autoupdate a Docker `config.json` with the credentials, for example after `docker login ghcr.io` on the host:

```yaml
    volumes:
      - ./config.json:/config/config.json:ro
```

Use a token that can only read packages. Credential helpers (`credsStore`) are not supported; the file needs the `auths` entries themselves.
