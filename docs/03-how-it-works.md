# How updates work

Every `AUTOUPDATE_INTERVAL`, for each running container with the label:

1. Read the settings of the image the container runs now.
2. Pull the container's image tag (for example `ghcr.io/example/app:latest`).
3. If the tag still points at the image the container runs, stop here.
4. Stop the container (with its own stop timeout) and rename it to `<name>-autoupdate-old`.
5. Create a new container with the same name and settings on the new image, and start it.
6. Wait until it is healthy (if the image or container has a health check, up to `AUTOUPDATE_HEALTH_TIMEOUT`) or has kept running for `AUTOUPDATE_SETTLE`.
7. Remove the old container and, with `AUTOUPDATE_CLEANUP`, the old image.

If creating, starting or waiting fails, the new container is removed and the old one is renamed back and started again. The failure is logged and retried on the next check (so a broken release is retried every interval until a fixed one is published).

## What is kept

The new container gets the old container's configuration as Docker reports it, minus what came from the old image:

- **Kept:** environment variables you set, volumes and bind mounts, published ports, networks with their aliases, static IPs and links, labels (including `com.docker.compose.*`, so Compose still manages the container), restart policy, resource limits, user, hostname you set, and everything else in the container's host configuration.
- **Taken from the new image:** environment variables, command, entrypoint, working directory, labels, exposed ports and volumes that the old image defined and you didn't change. So a new release's new defaults apply.
- **Dropped:** the generated hostname (the container ID) and addresses Docker assigned at runtime.

## Containers that share a network

A container can join another container's network (`network_mode: container:<name>`, or `service:<name>` in Compose), as a VPN client's sidecars do. Docker saves that as the other container's ID, so when that container is recreated they are left without a network, and a restart doesn't help.

So after a container is updated, autoupdate recreates every running container that shares its network, labelled or not, so they join the new one. Each keeps its settings and its image (it isn't pulled), is checked and rolled back like an update, and is reported as `recreated` (or `rolled_back` / `failed`) to the [webhook](02-configuration.md#notifications). A rolled-back update leaves them alone.

## Limits

- Containers that share the network of autoupdate's own container are not recreated; restart them by hand.
- Containers are updated one at a time, in no particular order.
- Only running containers are checked.
