# FaasBuildRunnerMemoryPinned

The unit-release build runner (`faas-build-runner.service`, installed by
`deploy/ansible/build_runner.yml`) runs on the control plane, capped at
MemoryHigh 12G and MemoryMax 13G. When it sits at MemoryHigh, the kernel
throttles every process in the unit. A job's worker then stalls until GitHub
reports "The self-hosted runner lost communication with the server", and no
unit release builds.

## Alerts

- `FaasBuildRunnerMemoryPinned` (warn): the unit's anonymous memory
  (`memory.stat` `anon`) has been at 90% or more of `memory.high` for 30
  minutes. It ignores page cache: a warm Go build cache keeps
  `memory.current` near the limit on a healthy idle runner, and the kernel
  reclaims that cache on demand. A release build stays near 4 GB of anon.
  The tests of `pkg/apid/apidserver` take about 10 GB for a few minutes, only
  when a merge needs them; nothing healthy holds that for 30 minutes.
- `FaasBuildRunnerReaperStale` (warn): `faas-build-runner-reap.timer` has not
  written its gauges for 30 minutes.

## How orphans are cleared

A cancelled or dead build job can leave its `go test`, `go build` and
compiler processes running. Two mechanisms clear them:

1. **The job hook** (`/usr/local/bin/faas-build-runner-job-cleanup.sh`) kills
   them at the start and end of every job. It works only while jobs reach it.
2. **The reaper** (`faas-build-runner-reap.timer`, every 5 minutes, as root)
   doesn't depend on a job. With no `Runner.Worker` running, it kills every Go
   tool process of the runner account that is older than a minute. With a job
   running, it kills only those older than 45 minutes, which is longer than
   the build job's 40-minute timeout. It checks for a running job again just
   before each kill, so a job that starts during a sweep keeps its first go
   command. It logs each kill to the journal.

On 2026-12-08 a worker died mid-build without running its post-job hook. Its
orphaned `go test` held the unit at MemoryHigh for two days. Every later
worker died before its pre-job hook, so the hook alone could not recover. The
reaper exists for that case.

## Check

```sh
cat /var/lib/node_exporter/textfile_collector/faas_build_runner.prom
systemctl status faas-build-runner-reap.timer
journalctl -u faas-build-runner-reap.service --since '2 hours ago'
cg=$(systemctl show -p ControlGroup --value faas-build-runner.service)
grep -E '^(anon|file) ' /sys/fs/cgroup$cg/memory.stat
cat /sys/fs/cgroup$cg/memory.high /sys/fs/cgroup$cg/memory.events
systemd-cgls -u faas-build-runner.service
ps -o pid,ppid,etime,rss,args -u faas-builder --sort=-rss | head
```

## Recovery

- **`the tests hit the step's 25-minute limit` in the build log:** a compile
  has probably outgrown the memory limit. The largest is
  `pkg/apid/apidserver`'s tests (9.9 GB on 2026-12-23). Raise `faas_runner_memory_high` and `faas_runner_memory_max` in
  `deploy/ansible/build_runner.yml` if the control plane has the memory free,
  or split the package.
- **The reaper killed something and memory fell:** nothing to do. The next push
  or the 10-minute schedule builds again.
- **A large process the reaper does not match** (not a Go tool, or a young one
  while a job runs): check that no build is in progress (`pgrep -f
  Runner.Worker`, or the release-units run list), then kill it by PID.
- **The unit stays pinned with no job and no stray process:** restart the
  runner when it is idle: `sudo systemctl restart faas-build-runner`. It holds
  no production credentials and restarts on its own.
- **`FaasBuildRunnerReaperStale`:** `sudo systemctl restart
  faas-build-runner-reap.timer`, then read the service's journal. If the
  timer is missing, re-run `deploy/ansible/build_runner.yml`.
