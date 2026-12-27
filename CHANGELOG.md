# Changelog

All notable changes to Boxhand-Agent. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions are the tags `v<version>`;
changes before 0.1.0 are named by date.

## [0.4.0] - 2026-12-27

Needs tsbox 0.10.1 (`github.com/rif223/tsbox v0.10.1`); works with tsboxd 0.7 or newer.

### Added

- **JavaScript runtimes (tsbox 0.10):** starting a single script can name the runtime (`"runtime": "quickjs"`,
  `tsbox run --runtime`); the daemon has to allow it (`tsbox daemon --allow-runtime v8,quickjs,deno`). The status
  reports the runtimes of the image. This needs a `tsbox` CLI 0.10 next to the agent (`--tsbox`).

## [0.3.0] - 2026-12-10

Needs tsbox 0.9.0 (`github.com/rif223/tsbox v0.9.0`); works with tsboxd 0.7 or newer.

### Fixed

- **Edited files take effect again with tsbox 0.9:** tsboxd 0.9 builds a box from the snapshot of its scripts'
  folder that a client uploaded (build contexts), not from the files. Updating, starting and restarting a box
  (also from schedules) now uploads the folder again first, like the tsbox CLI, so files edited through the agent
  are built. Against an older tsboxd nothing changes.

### Changed

- With tsboxd 0.9 the `tsbox` CLI next to the agent (`--tsbox`) has to be 0.9 too: an older CLI sends scripts by
  path, which the system daemon refuses.

## [0.2.0] - 2026-11-29

### Added

- **Files of a box:** `GET /api/boxes/{name}/files`, `GET`/`PUT /api/boxes/{name}/file` list, read and write
  the folder of a box (the common directory of the entry files of its scripts, like a service of docker
  compose), with the rules of project files; Boxhand shows them as a file tree. Before, only the entry file was
  reachable.

## [0.1.0] - 2026-11-29

Needs tsbox 0.7.0 (`github.com/rif223/tsbox v0.7.0`).

### Added

- **Health checks (tsbox 0.5+):** `POST /api/boxes/{name}/health` runs the checks of a running box now (one
  script with `?script=`); health checks can be set when starting a single script and changed for a box, like
  in Boxhand. An older tsboxd answers 404.
- **Network view (tsbox 0.7+):** `GET /api/network` reports the gateway of tsboxd, the exposed boxes with their
  endpoints and the websites each box may reach. The agent never turns the gateway on.
- Starting a single script can expose the box through the gateway (`"expose": true`, `tsbox run --expose`).

## 2026-11-28

### Changed

- Support tsbox 0.4.1.

## 2026-11-26

### Changed

- Use tsbox 0.3: every box needs a driver.
