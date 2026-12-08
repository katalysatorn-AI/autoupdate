#!/bin/sh
# End-to-end test against a real Docker Engine, with a throwaway local
# registry. Builds the autoupdate image, then checks that it:
#   1. moves a labelled container to a new image of its tag, keeping its
#      settings (env, network alias) and taking the new image's defaults,
#   2. leaves unlabelled containers alone,
#   3. recreates containers that share its network (network_mode
#      container:<name> and container:<ID>) so they join the new one,
#   4. rolls back when the new image does not start,
# once through a socket proxy (as in compose.example.yml) and once on the
# Docker socket directly.
# Everything it creates is named autoupdate-e2e-* and removed at the end.
#
#   scripts/e2e.sh            (needs Docker; uses port 5099 on 127.0.0.1)
set -eu

PORT=${E2E_PORT:-5099}
REG=localhost:$PORT
IMG=$REG/autoupdate-e2e-demo:latest
# Its own label, so the run never touches other labelled containers on the
# same Docker (such as production ones using autoupdate.enable).
LABEL=autoupdate-e2e.enable
NET=autoupdate-e2e-net
WORK=$(mktemp -d)
cd "$(dirname "$0")/.."

cleanup() {
  docker rm -f autoupdate-e2e-registry autoupdate-e2e-proxy autoupdate-e2e-demo autoupdate-e2e-demo-autoupdate-old autoupdate-e2e-other autoupdate-e2e-side-name autoupdate-e2e-side-id >/dev/null 2>&1 || true
  docker network rm $NET >/dev/null 2>&1 || true
  docker image rm autoupdate:e2e >/dev/null 2>&1 || true
  docker image ls -q autoupdate-e2e-keep | xargs -r docker image rm -f >/dev/null 2>&1 || true
  docker image ls -q "$REG/autoupdate-e2e-demo" | xargs -r docker image rm -f >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# The image under test, and a demo image in three versions.
docker build -q -t autoupdate:e2e . >/dev/null
demo() { # demo <version> <cmd>
  # Keep the version now running tagged, as it is in production until the
  # updater pulls (a local build would otherwise drop it at once).
  docker image inspect "$IMG" >/dev/null 2>&1 && docker tag "$IMG" "autoupdate-e2e-keep:$1"
  printf 'FROM busybox:stable\nENV VERSION=%s\nCMD %s\n' "$1" "$2" >"$WORK/Dockerfile"
  docker build -q -t "$IMG" "$WORK" >/dev/null
  docker push -q "$IMG" >/dev/null
}
# Through the socket proxy, as in compose.example.yml ...
update_proxy() {
  docker run --rm --network $NET -u 65534:65534 -e DOCKER_HOST=tcp://autoupdate-e2e-proxy:2375 \
    -e AUTOUPDATE_LABEL=$LABEL -e AUTOUPDATE_SETTLE=3s -e AUTOUPDATE_DEBUG=${AUTOUPDATE_DEBUG:-false} autoupdate:e2e -once
}
# ... and on the Docker socket directly.
update_socket() {
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -e AUTOUPDATE_LABEL=$LABEL -e AUTOUPDATE_SETTLE=3s -e AUTOUPDATE_DEBUG=${AUTOUPDATE_DEBUG:-false} autoupdate:e2e -once
}

docker run -d -q --name autoupdate-e2e-registry -p 127.0.0.1:$PORT:5000 registry:2 >/dev/null
sleep 2
docker network create $NET >/dev/null
docker run -d -q --name autoupdate-e2e-proxy --network $NET -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -e CONTAINERS=1 -e IMAGES=1 -e POST=1 -e ALLOW_START=1 -e ALLOW_STOP=1 ghcr.io/tecnativa/docker-socket-proxy:latest >/dev/null
demo 1 '["sleep", "3600"]'
docker run -d -q --name autoupdate-e2e-demo --label $LABEL=true --network $NET --network-alias web \
  -e USER_SETTING=keep "$IMG" >/dev/null
docker run -d -q --name autoupdate-e2e-other --network $NET "$IMG" >/dev/null

echo "== 1. update to version 2 (through the socket proxy)"
demo 2 '["sleep", "3600"]'
update_proxy
env=$(docker inspect -f '{{join .Config.Env " "}}' autoupdate-e2e-demo)
case "$env" in *VERSION=2*) ;; *) fail "demo not on version 2: $env" ;; esac
case "$env" in *USER_SETTING=keep*) ;; *) fail "container env lost: $env" ;; esac
aliases=$(docker inspect -f "{{json (index .NetworkSettings.Networks \"$NET\").Aliases}}" autoupdate-e2e-demo)
case "$aliases" in *'"web"'*) ;; *) fail "network alias lost: $aliases" ;; esac
[ "$(docker inspect -f '{{.State.Running}}' autoupdate-e2e-demo)" = true ] || fail "demo not running"
docker inspect autoupdate-e2e-demo-autoupdate-old >/dev/null 2>&1 && fail "old container left behind"
echo "ok"

echo "== 2. unlabelled container untouched"
case "$(docker inspect -f '{{join .Config.Env " "}}' autoupdate-e2e-other)" in *VERSION=1*) echo ok ;; *) fail "unlabelled container was updated" ;; esac

echo "== 3. containers sharing its network rejoin the new one (through the socket proxy)"
docker run -d -q --name autoupdate-e2e-side-name --network container:autoupdate-e2e-demo busybox:stable sleep 3600 >/dev/null
docker run -d -q --name autoupdate-e2e-side-id --network "container:$(docker inspect -f '{{.Id}}' autoupdate-e2e-demo)" busybox:stable sleep 3600 >/dev/null
demo 2b '["sleep", "3600"]'
update_proxy
case "$(docker inspect -f '{{join .Config.Env " "}}' autoupdate-e2e-demo)" in *VERSION=2b*) ;; *) fail "demo not on version 2b" ;; esac
host=$(docker exec autoupdate-e2e-demo hostname)
for s in autoupdate-e2e-side-name autoupdate-e2e-side-id; do
  [ "$(docker inspect -f '{{.State.Running}}' $s)" = true ] || fail "$s not running"
  [ "$(docker exec $s hostname)" = "$host" ] || fail "$s not in the new demo container's network"
  docker inspect $s-autoupdate-old >/dev/null 2>&1 && fail "old $s left behind"
done
# Docker stores container:<name> as the ID it named, so both now name the new one.
want="container:$(docker inspect -f '{{.Id}}' autoupdate-e2e-demo)"
for s in autoupdate-e2e-side-name autoupdate-e2e-side-id; do
  [ "$(docker inspect -f '{{.HostConfig.NetworkMode}}' $s)" = "$want" ] || fail "$s not pointed at the new container"
done
echo "ok"

echo "== 4. broken version 3 is rolled back (on the socket)"
demo 3 '["sh", "-c", "exit 1"]'
if update_socket; then fail "a failed update reported success"; fi
case "$(docker inspect -f '{{join .Config.Env " "}}' autoupdate-e2e-demo)" in *VERSION=2b*) ;; *) fail "not rolled back to version 2b" ;; esac
[ "$(docker inspect -f '{{.State.Running}}' autoupdate-e2e-demo)" = true ] || fail "old container not running after rollback"
echo "ok"

echo "PASS"
