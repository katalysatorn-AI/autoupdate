# autoupdate

Keeps opted-in Docker containers on the latest image of their tag: label a container `autoupdate.enable=true`, and autoupdate pulls its tag every few minutes and recreates it on a new image with the same settings, rolling back if the new container doesn't start.

- [Setup](01-setup.md): run it with a socket proxy, opt containers in, private registries.
- [Configuration](02-configuration.md): environment variables.
- [How updates work](03-how-it-works.md): what is kept, rollback, limits.
