# Events: operator notes

Operator material moved out of the customer page [events](../events.md) when it
was published (ADR-20261224190000).

## Workflow event starts

Set `FAAS_WORKFLOWS_ENABLED=1` on apid and schedd and configure the gateway
executor. Apply the migration and upgrade schedulers before customers deploy
event-triggered workflows: older schedulers cannot interpret workflow recipients
safely. Before rolling back binaries, drain accepted workflow receipts and
finish or cancel their runs. See [ADR-432](../adr/432-event-workflow-starts.md)
and [ADR-648](../adr/648-independent-workflow-event-routing.md).

## Independent recipient routing

It is on by default ([ADR-647](../adr/647-independent-event-routing-default.md)).
Each captured candidate has its own one-minute lease, renewed while a scheduler
is still routing it (ADR-20261028131500). On schedd, an unset
`FAAS_EVENT_RECIPIENT_CLAIMS_ENABLED` or the value `1` enables adoption; any other
nonempty value disables it.

- Before a mixed-version upgrade, set it to `0` on every scheduler. Enable it
  after the migrations are applied and all API and scheduler writers support
  recipient ownership, atomic admission and atomic workflow recipient admission.
- Disabling adoption continues draining already adopted receipts. It does not
  make old binaries safe to restore.
- Receipts without snapshots keep legacy routing. With adoption disabled, new
  receipts, including those with workflows, keep whole-event ownership.
- Subscription backfill jobs keep their recipient routing under either setting.
  Start new jobs after the fleet upgrade is complete.

The ownership model is [ADR-606](../adr/606-independent-event-recipient-routing.md);
the atomic handoff and its upgrade boundary are
[ADR-613](../adr/613-atomic-event-routing-handoff.md).

## Migrations

- Retention health ([ADR-912](../adr/912-event-retention-health.md)): apply the
  migration before upgrading binaries. Before rolling it back, remove the alert
  rules and downgrade binaries.
- Consumer backlog ([ADR-617](../adr/617-event-consumer-backlog-inspection.md)):
  apply it and the consumer origin migration before upgrading the API.
- Subscription retry policies and delivery age limits: apply the migration and
  upgrade all routing workers before enabling.
