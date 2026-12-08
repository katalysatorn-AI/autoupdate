# Changelog

All notable changes to autoupdate, newest first. Versions follow [Semantic Versioning](https://semver.org).

## 0.3.1 (2026-12-09)

### Changed
- The project moved to the `katalysatorn-AI` GitHub organization. Images are now published as `ghcr.io/katalysatorn-ai/autoupdate`; switch your compose file to the new name. The old `ghcr.io/katalysatorn/autoupdate` images stay available but get no new releases.

## 0.3.0 (2026-12-08)

### Added
- Containers that share an updated container's network (`network_mode: container:<name>` or `service:<name>`) are recreated to join the new one, instead of being left without a network. They keep their image and settings, and are reported as `recreated` to the webhook (#3).

### Fixed
- The end-to-end test uses its own label, so it no longer checks other labelled containers on the same Docker (#3).

## 0.2.0 (2026-12-08)

### Added
- Optional webhook notifications: set `AUTOUPDATE_WEBHOOK_URL` to get a JSON message after each update, rollback or failed update. Its `text` field works with Slack- and Mattermost-style incoming webhooks as-is.

## 0.1.0 (2026-12-07)

### Added
- Keeps containers labelled `autoupdate.enable=true` on the latest image of their tag, rolling back when the new container does not start (#1).
