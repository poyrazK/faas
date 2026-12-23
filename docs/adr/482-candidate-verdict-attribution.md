# ADR-482: Candidate verdict attribution and durable verification recovery

Status: accepted

Date: 2026-10-03

## Context

ADR-481 recovers temporary challenge-publication failures using the existing
snapshot-written notification outbox. After a successful publication, a
transport timeout or a public gateway refusal can still become a terminal
application smoke failure. An app-authored 503 and a gateway-authored 503 take
the same path because the verifier interprets error status before inspecting
ADR-433's authenticated response proof. Only connectivity success currently
requires the proof; explicit HTTP health checks accept a deployment ID alone.

## Decision

Every candidate check requires matching deployment identity and a proof bound
to the current challenge before interpreting a response as an app verdict.
The gateway already strips guest/inbound evidence headers and writes this
proof only after receiving candidate upstream headers, over both supported
forwarders. Selecting a target is insufficient evidence. Candidate redirects
are never followed for either contract; a redirect remains connectivity
evidence, while an explicit HTTP health path continues to require 2xx.

A proven candidate response retains ordinary health/status evaluation and its
existing verifier retry budget. An unproven error response, missing/invalid
proof, or different deployment yields a typed unavailable-verification error.
Transport errors, including a truncated otherwise acceptable response, yield a
separate typed transport reason. They remain unattributed: the response cannot
establish whether the app, gateway, network, or platform caused the failure.
A proven unhealthy HTTP status remains a negative app verdict even if its
diagnostic body cannot be read. Malformed/non-HTTP origins and absent verifier
configuration remain terminal configuration failures. The legacy unpinned
Verify wrapper retains its ordinary status-based behavior.

Use fixed safe error text and bounded reason codes. HTTP status is retained;
sanitized problem identifiers remain diagnostics and cannot establish origin.
Underlying transport causes are available through errors.Is but their text is
excluded from receipts and outbox logs because it may contain a challenge or
URL credential. No response body or token is stored in recovery progress.

Reuse ADR-481's existing outbox, attempt fence, five-minute persisted deadline,
retry eligibility floor and cancellation guard. Persist the actual bounded
last_error_code: smoke_authorization_unavailable, smoke_gateway_unavailable,
smoke_transport_unavailable, smoke_response_unproven, or
smoke_deployment_mismatch. Switching reasons cannot renew the window.

For publication-only recovery, bound publication while retaining the ordinary
candidate probe budget as in ADR-481. For gateway/transport/evidence recovery,
also cap requests lacking a proven candidate verdict by the persisted deadline.
Once a proven candidate response arrives, ordinary app-health retries apply;
the shorter unavailable-verification deadline cannot truncate those retries.
If the deadline expires during unavailable-response backoff, retain the last
observed reason rather than creating a new cancelled request.

On recovery-window exhaustion, commit the failed receipt, terminal deployment
state and failure outcome atomically using ADR-434. Keep error
deployment_verification_unavailable, with the last actual reason in stage
progress; the message directs the user to app and gateway diagnostics without
claiming platform blame for an unknown transport failure. The predecessor
continues serving and failure events follow the commit. Completion, consumer
interruption, concurrent cancellation and evidence-write failures keep their
existing semantics. No queue, migration, public deployment state, quota or VM
lifecycle changes.

## Consequences

A temporary gateway or transport outage can recover the same deployment across
an imaged restart. A proofless 200 cannot promote a candidate, and guest-shaped
problem JSON cannot turn an unproven response into an application failure.
Operators can distinguish retry reasons without reading application bodies.

All gateways must provide ADR-433 response proof before this imaged version is
enabled for explicit HTTP health checks. Older gateways leave verification
unavailable and cannot promote a candidate. Existing outbox attempt limits and
dead-letter policy still apply during prolonged database/consumer outages; no
independent timer guarantees a terminal transition exactly at the deadline.

TestCandidateProofControlsFailureAttribution pins both contracts across 2xx,
redirects, access errors, 429 and 5xx with/without authenticated evidence.
TestVerificationTransportFailureIsUnattributedAndSecretSafe pins safe causes.
TestProvenAppVerdictRetainsOrdinaryProbeBudgetDuringRecovery pins timeout scope.
TestHostingUnavailableVerificationRecoversAfterRestart and
TestHostingUnavailableDeadlineKeepsReasonAndAtomicVerdict pin handler recovery
and terminal persistence. TestPgHostingGatewayOutboxRecoversAfterRestart and
TestPgHostingTransportOutboxRecoversAfterRestart exercise the production outbox
against PostgreSQL. TestHostingVerificationRecoveryReasonsShareDeadline pins
PostgreSQL/memory parity across changing outage reasons.

## Amendment 1 (2026-11-18): a crash-looping candidate is the app's verdict

A candidate whose process keeps exiting after readiness never produces
proven evidence: the gateway answers the probe with a bare 502 or the
connection fails, both unavailable evidence under this ADR. The deploy then
waited out the recovery window and failed as `deployment_verification_unavailable`,
"inspect deployment and gateway diagnostics". That sent its owner to the
platform instead of the app's logs. In the 2026-11-18 coding-agent eval, a Flask
app whose gunicorn workers could not import their module failed this way.
The agent concluded the platform's challenge was blocked by the app's auth.

Schedd's liveness evidence is independent of the public route. When a probe
is unavailable, imaged rereads the candidate. If schedd has parked it for
liveness exhaustion (`deployments.parked_reason = liveness_exhausted`, set
after confirmed restarts of the candidate's own process), the verification
ends at once:
- The deployment fails with `app_startup_crash`, the existing customer-caused
  code.
- Its message gives the restart count and the `gregale logs` command for the
  candidate.
- The receipt records `smoke_candidate_crash_loop`.

The same check runs when the recovery window expires. A failed read keeps the
outage path. Infrastructure-correlated restarts never count toward the park
(schedd excludes them), so a platform outage still ends as unavailable.

## Amendment 2 (2026-12-20): a memory-starved candidate is the app's verdict

A candidate can also stop answering without exiting: when its guest is out of
memory, the probe gets no reply while requests are in flight. vmmd labelled
that `liveness_infrastructure`, which never counts toward the park, so the
deploy failed as `deployment_verification_unavailable` with a retry hint. On
2026-12-20 a Free-plan Flask app created at 128 MB had 9 of 103 MiB free and
failed twice this way.

The guest's own memory-pressure report (ADR-1155, ADR-20261102124306) is the
evidence that separates the two:
- vmmd keeps the latest report on the live instance. A transport failure on an
  instance that reported pressure in the last three minutes is
  `liveness_memory_starved`, a budgeted reason. Without a report the failure
  stays `liveness_infrastructure`.
- schedd records the app's memory-pressure rollup even when another scheduler
  owns the instance, as long as this node hosts it. Before, the report was
  rejected and the rollup stayed empty.
- When imaged finds the candidate parked for liveness exhaustion and the app's
  rollup has a report at or after the deployment's creation, the deployment
  fails with `app_runtime_oom`, the existing customer-caused code. The message
  gives the free and total memory and the `gregale app <slug> --ram <MB>`
  command. The receipt records `smoke_candidate_out_of_memory`.

A missing rollup or a failed read keeps the crash-loop verdict. A platform
outage without a guest pressure report still ends as unavailable.
