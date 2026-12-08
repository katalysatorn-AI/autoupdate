# autoupdate

[![Caveman](https://img.shields.io/badge/written_with-caveman-orange?style=flat-square)](https://github.com/JuliusBrussee/caveman)

Keeps Docker containers on the latest image of their tag. Label a container `autoupdate.enable=true`; every few minutes autoupdate pulls its image tag and, when the tag points at a new image, recreates the container with the same settings. If the new container exits or turns unhealthy, the old one is put back.

- **Opt-in:** only labelled containers are touched.
- **Same settings:** env, volumes, ports, networks and aliases, labels (including Docker Compose's), restart policy and limits carry over; the new image's own defaults (env, command, labels) apply.
- **Safe:** rollback on a failed start or health check; works through a [socket proxy](https://github.com/Tecnativa/docker-socket-proxy), so autoupdate itself never sees the Docker socket.
- **Notifies:** optional webhook after each update, rollback or failed update.
- **Small:** one static Go binary on an empty image, no dependencies.

## Quick start

```sh
curl -O https://raw.githubusercontent.com/katalysatorn-AI/autoupdate/main/compose.example.yml
docker compose -f compose.example.yml up -d
```

Then opt a container in, in its own compose file:

```yaml
services:
  app:
    image: ghcr.io/example/app:latest
    labels:
      autoupdate.enable: "true"
```

See the [docs](docs/README.md) for configuration, private registries and how updates work.

## Development

```sh
go test ./...        # unit tests (fake Docker Engine)
scripts/e2e.sh       # end-to-end against a real Docker, with a local registry
```

## License

Source-available under the [Katalysatorn Noncommercial License 1.0.0](LICENSE.md). Free for personal, hobby, study and research use, and for charities, schools, educational institutions and public research organizations. Commercial and government use needs a paid license (email me@katalysatorn.xyz).
