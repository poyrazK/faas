# FaasDaemonNotScraped

Severity: warn. Source: `deploy/ansible/roles/prometheus/files/faas.rules.yml`.

## Symptom

A daemon's systemd unit has been active on the control plane for 10 minutes,
but Prometheus has no scrape job for it. The daemon may be healthy. Its metrics
are missing, and alerts on them, including `up == 0`, cannot fire.

`job="node"` means node_exporter itself has no job. The other daemons then
cannot be checked either.

## Check

```bash
grep job_name /etc/prometheus/prometheus.yml
curl -s 'http://127.0.0.1:9095/api/v1/query?query=count+by+(job)+(up)'
```

Find the job in `prom_targets`
(`deploy/ansible/roles/prometheus/defaults/main.yml`). The usual cause is an
`enabled:` variable, such as `faas_agentd_managed`, that was not loaded when
`prometheus.yml` was rendered.

## Recover

1. Make sure the variable is set in `group_vars/control_plane` or the deploy
   environment, not only on one run's command line.
2. Render `prometheus.yml` again with the `prometheus` role, or with the next
   control-plane release.
3. Check that `up{job="<job>"}` is 1. Metrics from the gap are lost: restart
   any observation window that relied on them.

For a new daemon, add its job to `prom_targets` and its unit to the alert's list.
