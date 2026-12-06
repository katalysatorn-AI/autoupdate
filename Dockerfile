# Static binary on an empty image.
FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY *.go ./
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /autoupdate .

FROM scratch
COPY --from=build /autoupdate /autoupdate
# Runs as root so it can use a mounted /var/run/docker.sock. With a socket
# proxy (DOCKER_HOST=tcp://...), set `user: 65534:65534` in compose.
ENTRYPOINT ["/autoupdate"]
