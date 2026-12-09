# ADR-20261208170000 · Compose ulimits on the app process

- **Status:** accepted (owner, 2026-12-08: "build it")
- **Date:** 2026-12-08
- **Related:** [ADR-20261208130000](20261208130000-compose-build-options.md)
  (build.ulimits), [ADR-20261208090000](20261208090000-compose-hostname-extra-hosts.md)
  (the same manifest path), [ADR-20261025111339](20261025111339-guest-container-runtime-parity.md)
  (container-like guest environment).

## Context

The scan ignored a service's `ulimits` with a warning ("each service runs in
its own microVM"). guest-init already raises every app's open-files limit to
65,536 soft / 1,048,576 hard, so the most common request (`nofile`) is met.
The others are not: Elasticsearch and OpenSearch set `memlock: -1` so they can
lock their heap, and some files lower `nproc`, `core` or `stack`.

## Decision

- The scan reads `ulimits` (a number for soft and hard, or `{soft, hard}`;
  Docker's names; -1 is unlimited) and interpolates it like other service keys.
  `api.ValidateUlimits` checks it, the same rules as `build.ulimits`. `nofile`
  is at most the guest kernel's `fs.nr_open` (`GuestOpenFilesHardLimit`) and
  never unlimited, since the kernel refuses that. The scan used to ignore the
  key, so a value it cannot apply is a warning and is left out; it never fails
  the scan.
- The limits travel as the app's `ProjectUlimits`, into the guest manifest
  (`AppManifest.Ulimits`, `omitempty`) and the plan (`PlanWorkload.Ulimits`).
  Like `hostname`, they are a manifest change, not layer content.
- guest-init applies them to the main app process only. Sidecars, workers,
  jobs and app tasks keep the guest defaults. Go's `exec.Cmd` cannot set
  limits on a child before it runs, and a limit set after `Start` would race
  the app's own startup, for example Elasticsearch's `mlockall`. So the app
  starts through guest-init itself (`/proc/self/exe`, argv[0]
  `guest-init-ulimit-exec`, the precedent of the copy-out helper) as the app
  user. The helper sets the limits on itself and `execve`s the app, so the
  pid, environment, descriptors and cgroup are the app's from the start.
- An unprivileged process may lower a limit but not raise a hard one. PID 1
  therefore first raises its own hard limit for each requested resource that
  is above its current one. It never lowers its own limits, so guest-init
  keeps working with a low `nofile` or `nproc` requested for the app. A limit
  the helper cannot set fails the start with
  `guest-init: ulimits: …`, as Docker fails the container.
- No disk or snapshot cost: limits are process state carried in guest memory.

## Release skew

The manifest decoder ignores unknown keys, so an older guest-init starts the
app with the guest defaults (the previous behaviour, minus the warning). The
next deploy after the runtime release applies them.
