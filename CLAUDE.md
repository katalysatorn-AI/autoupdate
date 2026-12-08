# CLAUDE.md

Guidance for Claude Code when working in this repository.

autoupdate: a small Go program (stdlib only) that keeps Docker containers
labelled `autoupdate.enable=true` on the latest image of their tag.

- `main.go`: env config and the check loop. `updater.go`: the update and
  rollback logic. `docker.go`: minimal Engine API client (raw JSON maps, so
  unknown fields survive a recreate). `ref.go`: image references and registry
  auth.
- Docs for users in `docs/` (served by docs-hub as project `autoupdate`).
  Keep them deployment-agnostic.

## Building and testing

No Go toolchain on the laptop: run on the PC (`phiseus`) in a container:

```sh
docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -e GOCACHE=/tmp/gocache \
  -v "$PWD":/src -w /src golang:1-alpine sh -c 'gofmt -l .; go vet ./... && go test ./...'
scripts/e2e.sh   # real Docker + local registry; creates and removes autoupdate-e2e-*
```

Unit tests use an in-memory fake Engine (`updater_test.go`) that behaves like
the containerd image store (an image is gone once its tag moves), so keep
reading the old image's config before pulling.

## Releasing

SemVer; the version comes from the `vX.Y.Z` tag (no version file). Tag the
merge commit, push the tag, `gh release create`. CI publishes
`ghcr.io/katalysatorn-ai/autoupdate:X.Y.Z`, `X.Y` and `latest`.
