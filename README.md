<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/glabby-logotype-white.png">
    <img src="assets/brand/glabby-logotype-black.png" alt="glabby" width="300">
  </picture>
</p>

<p align="center"><b>A keyboard-first terminal UI for GitLab.</b></p>

<p align="center">
  <a href="https://gitlab.com/yagizkambak/glabby/-/releases"><img src="https://img.shields.io/gitlab/v/release/yagizkambak%2Fglabby?sort=semver&label=release&color=FC6D26" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/go-1.27-00ADD8" alt="Go 1.27">
  <img src="https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20windows-555" alt="Linux, macOS and Windows">
</p>

<p align="center">
  <a href="#installation">Installation</a> ·
  <a href="#getting-started">Getting started</a> ·
  <a href="#keyboard-reference">Keys</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#privacy">Privacy</a> ·
  <a href="README.tr.md">Türkçe</a>
</p>

<p align="center"><img src="assets/screenshots/graph.png" alt="A failed pipeline in glabby: stages, the selected job, its timeline and details" width="860"></p>

glabby brings the GitLab pages you keep open all day into one terminal:
pipelines and their graph, live job logs, merge requests, deployments, packages
and container images. Read them and act on them without leaving the keyboard.

## Highlights

- **Pipelines at a glance.** Stages or the `needs` graph, what a job waits for
  and what waits for it, a timeline with queue and run time, upstream and
  downstream pipelines, and the live log one key away.
- **Act where you read.** Start, retry, cancel and play jobs; approve and merge;
  roll back a deployment. Every write asks for confirmation or opens a form
  first, and a read-only token turns writes off (`[ro]`).
- **Gentle on the API.** Only the screen on top polls, polling slows down as
  your rate limit shrinks, and one GraphQL query replaces many REST calls.
- **Many servers, one tool.** kubectl-style contexts for gitlab.com and
  self-managed instances, each with its own project and registry host.
- **Safe with untrusted text.** Job logs, names and messages are sanitised
  before they are drawn, so they cannot send escape sequences to your terminal.

## Features

| Screen | Command | What it is for |
| --- | --- | --- |
| Pipelines | `:pipelines` (`pl`) | list, search, start, retry, cancel; `enter` opens the graph, the timeline and the job logs |
| Merge requests | `:merge_requests` (`mr`) | pipeline, approvals and merge state; approve, merge, rebase, draft |
| Environments | `:environments` (`env`) | latest deployments; approve, reject, roll back, stop |
| Jobs | `:jobs` (`j`) | the last 100 jobs by status; retry, cancel, play, download artifacts |
| Schedules | `:schedules` (`sch`) | readable cron and a countdown; run now, switch on and off |
| Runners | `:runners` (`rn`) | project and group runners and their jobs; pause and resume |
| Packages | `:packages` (`pkg`) | versions, files, checksums, install commands, downloads |
| Container images | `:registry` (`cr`) | repositories and tags; copy `docker pull` by tag or digest |
| Projects, contexts | `:projects`, `:contexts` | switch project or server |
| Themes | `:theme` | 18 colour themes with live preview, one of them colour-blind safe |
| Rate limit, about | `:ratelimit`, `:about` | API budget; version, session and diagnostics to copy |

While a pipeline graph or job log is open, glabby tells you when it finishes and
rings the terminal bell (`--no-bell` turns the bell off).

## Requirements

- gitlab.com or a self-managed GitLab (CE or EE). Fields an older server does
  not know are left out; approvals depend on the GitLab edition.
- A UTF-8 terminal. The themes are designed for a dark background.
- glabby does not replace or need [`glab`](https://gitlab.com/gitlab-org/cli),
  but it can use its login.

## Installation

### Prebuilt binaries

Download the archive for your system (Linux, macOS or Windows; amd64 or arm64)
from the [releases page](https://gitlab.com/yagizkambak/glabby/-/releases),
verify it against `checksums.txt` and put `glabby` on your `PATH`:

```bash
sha256sum --ignore-missing -c checksums.txt
tar xzf glabby_*_linux_amd64.tar.gz glabby
sudo install glabby /usr/local/bin/
```

The binaries are not signed. On macOS, remove the quarantine flag with
`xattr -d com.apple.quarantine glabby`.

### With Go

Requires Go 1.27.

```bash
go install gitlab.com/yagizkambak/glabby/cmd/glabby@latest
```

### From source

```bash
git clone https://gitlab.com/yagizkambak/glabby.git
cd glabby
make build        # writes bin/glabby
```

### Docker

```bash
docker build -t glabby .
docker run -it --rm -e GITLAB_TOKEN -e GITLAB_HOST \
  -v ~/.config/glabby:/home/app/.config/glabby:ro \
  glabby --no-telemetry
```

Create a context on the host first (see below); the container reads it and has
no keyring. Set `GITLAB_HOST` for a self-managed server. If the mounted
directory does not exist, Docker creates it as root and glabby cannot read it.

## Getting started

```bash
glabby config set-context work --host gitlab.com --project group/project
printf '%s\n' "$TOKEN" | glabby config set-token work
glabby config use-context work
glabby
```

Without a project (from `--project`, the context or the git remote of the
working directory) glabby opens the project picker. Press `:` for the command
palette; the bottom line of every screen lists its keys.

### Token

Create a personal access token (avatar → **Edit profile** → **Access Tokens**)
with one of these scopes:

| Scope | Access |
| --- | --- |
| `read_api` | read only, shown as `[ro]` in the top bar |
| `api` | read and write |

The token is read from standard input, never from the command line. glabby looks
for it in this order:

1. `GITLAB_TOKEN`, when `GITLAB_HOST` matches the context's host (an empty
   `GITLAB_HOST` counts as gitlab.com);
2. the system keyring (`config set-token`), bound to the context's host;
3. the `glab` configuration, after `glab auth login`. Its web login creates a
   token that expires after about two hours; a personal access token lasts
   longer.

In WSL the keyring is often locked, and a container has none: use
`GITLAB_TOKEN` there.

## Configuration

```bash
glabby config get-contexts
glabby config set-context NAME --host HOST [--project PATH] [--registry-host HOST] [--poll-interval 10s]
glabby config use-context NAME
glabby config delete-context NAME
glabby config set-theme ocean-depths
```

`--context NAME` uses another context for one run. `--registry-host` is for
servers whose images are pulled from a different name than GitLab reports
(`host[:port][/prefix]`; an empty value removes it).

The configuration lives in `$XDG_CONFIG_HOME/glabby/config.yaml` (by default
`~/.config/glabby/config.yaml`):

```yaml
theme: charcoal-orange
download_dir: ~/Downloads     # default: XDG_DOWNLOAD_DIR, else ~/Downloads
download_max_size: 2GiB       # larger files are not downloaded
```

A download never overwrites a file, and a cancelled one is removed. A file
whose extension is not on the allow-list (such as `.exe`) is saved as `.bin`.

## Keyboard reference

| Key | What it does |
| --- | --- |
| `:` | command palette (`tab` completes, `enter` opens, `esc` closes) |
| `esc` | back |
| `j` `k` | move |
| `g` `G` | first and last row of a list (`home` `end` in `:jobs`) |
| `/` | search, in lists and logs |
| `enter` | open the selected row |
| `:q`, `ctrl+c` | quit |

<details>
<summary>Pipelines, graph and job log</summary>

| Where | Key | What it does |
| --- | --- | --- |
| Pipelines | `n` | start a pipeline (branch or tag, `spec:inputs`, variables) |
| | `r` / `c` | retry / cancel the selected pipeline |
| Graph | `h` `j` `k` `l` | move between jobs and stages |
| | `enter` | open the log, or the upstream or downstream pipeline |
| | `n` / `t` | stages or needs / timeline or log tail |
| | `f` / `u` | next failed job / upstream pipeline |
| | `r` `c` / `R` `C` | retry, cancel the job / the whole pipeline |
| | `p` / `d` | play a manual job / download its artifacts |
| Job log | `f` | follow on and off |
| | `space` / `z` | fold the section / all finished sections |
| | `[` `]` | previous and next section |
| | `/`, `n` `N` | search, next and previous match |
| | `v`, `y` | select lines, copy |
| | `r` / `c` / `d` | retry / cancel / download artifacts |

</details>

<details>
<summary>Merge requests, environments and jobs</summary>

| Where | Key | What it does |
| --- | --- | --- |
| Merge requests | `enter` | graph of the last pipeline |
| | `a` / `u` | approve / unapprove |
| | `m` / `b` / `d` | merge / rebase / draft on and off |
| | `S` / `A` `V` `L` | state / author, reviewer, label filter |
| Environments | `tab` | between the list and the deployments |
| | `a` / `x` | approve / reject a waiting deployment |
| | `R` / `s` | roll back to the selected deployment / stop the environment |
| Jobs | `1`…`5` | failed, running, pending, manual, all |
| | `enter` / `g` | log / graph |
| | `r` `c` `p` / `d` | retry, cancel, play / download artifacts |

</details>

<details>
<summary>Schedules, runners, packages and images</summary>

| Where | Key | What it does |
| --- | --- | --- |
| Schedules | `R` / `space` | run now / active on and off |
| Runners | `enter` / `p` / `i` | jobs / pause and resume / count of instance runners |
| Packages | `enter` / `y` | open / copy the install command |
| | `S` / `t` | project or group / package type |
| Package | `tab`, `h` `l` | versions or files, install form |
| | `y` / `Y` / `d` | copy the command / the SHA-256 / download the file |
| Images | `enter`, `S` | tags, project or group |
| Tags | `y` / `Y` / `s` | `docker pull` by tag / by digest / sort |

</details>

Copying and downloading also work with a read-only token. A copied command never
contains the token and is refused for unsafe names. The pip and curl commands
are for a POSIX shell.

## Privacy

Telemetry is **off** until you opt in; the first start asks once. If you agree,
anonymous daily counts (random install id, version, OS, screens, actions,
theme) may be sent once a day. They never include an IP address, token, host,
project, branch, log or user name. This build has no endpoint unless
`glabby telemetry show` prints one.

- `glabby telemetry show` prints the exact payload.
- `glabby telemetry reset` starts over with a new id.
- `glabby config set-telemetry off`, `DO_NOT_TRACK=1` or `--no-telemetry` turn
  it off.

## Experimental features

`celebrate` (`--experimental celebrate`, or `experimental: [celebrate]` in the
configuration) shows a short celebration for production deploys and, from 15 to
31 December, for the first passed pipeline of the day. It is off by default;
sound also needs `celebrate_sound: true`.

## Troubleshooting

**`net/http: TLS handshake timeout` while `curl` works.** Your network drops
large TLS handshakes. glabby retries without the post-quantum key exchange;
`export GODEBUG=tlsmlkem=0` forces that from the start.

## Contributing

Bug reports and ideas are welcome as
[issues](https://gitlab.com/yagizkambak/glabby/-/issues). Please include the
diagnostics that `y` copies on the `:about` screen; they contain no user, host
or project name.

```bash
make build     # bin/glabby
make test      # go test -race ./...
make lint      # golangci-lint
```

## Security

Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md),
which also lists what glabby protects against.

## License

glabby is licensed under the [Apache License 2.0](LICENSE); see also
[NOTICE](NOTICE). Release notes are in [CHANGELOG.md](CHANGELOG.md) and citation
details in [CITATION.cff](CITATION.cff).

glabby is an independent project and is not affiliated with, endorsed by or
sponsored by GitLab Inc. GitLab is a trademark of GitLab Inc.
