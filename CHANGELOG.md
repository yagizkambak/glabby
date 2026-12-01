# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [1.0.0] - 2026-12-02

First public release.

### Added

- Pipelines with their stage and needs graph, timeline, upstream and downstream
  pipelines, and live job logs with sections, search and copy.
- Run, retry, cancel and play; new pipelines with `spec:inputs` and variables.
  Every write asks first; a read-only token shows `[ro]`.
- Merge requests (approve, merge, rebase, draft), environments (approvals,
  rollback, stop), jobs, schedules and runners.
- Packages with install commands, files and checksums; container images with
  `docker pull` by tag or digest; artifact downloads with progress.
- Contexts in the style of kubectl, a project picker, and tokens from
  `GITLAB_TOKEN`, the system keyring or `glab`.
- An API budget view, polling that slows down with the budget, 18 themes, an
  about screen, and notifications when a watched pipeline or job finishes.
- Opt-in anonymous telemetry: off until you say yes, and nothing is sent while
  no endpoint is configured.

### Experimental (opt-in)

- `celebrate`: a short celebration for production deploys and, 15-31 December,
  for the first passed pipeline of the day.

### Security

- glabby never puts the token in argv, logs, errors or the config file. A keyring
  token is bound to its host, and no token is sent after a redirect to another
  host. [SECURITY.md](SECURITY.md) lists the known limits.
- Server text is cleaned before it is drawn; API answers are bounded in size,
  items and time; copied commands are built from strictly checked names only.

[1.0.0]: https://gitlab.com/yagizkambak/glabby/-/releases/v1.0.0
