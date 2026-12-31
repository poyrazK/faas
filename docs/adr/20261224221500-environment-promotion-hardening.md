# ADR-20261224221500: Direct environment promotions finish, resume and roll back

- **Status:** proposed 2026-12-24
- **Date:** 2026-12-24
- **Amends:** ADR-590 (promotion out of a clone), ADR-20261019120022
  (snapshot-aware promotion), ADR-211 (plain environment clones)
- **Related:** ADR-093 (request budgets), ADR-20261205155648 (protected
  environments), ADR-20261031193635 (environment branches)

## Context

Environments, promotions and clones are candidates for beta. A review on
2026-12-24 found that the basic path, a promotion without release sets, was the
weakest one:

- It put services live one by one inside a 5 s request budget. When the budget
  ended after the first service, the promotion stayed `running`, every resume
  answered "stale" because its own new release had changed the target, and a
  rollback was refused because the promotion was running.
- A promotion out of a full clone needed revision pins that no production
  project has. With pins, it published production under a scope that does not
  hold the values of a project serving from `default`.
- It replaced a canary or split in the target, and its rollback restored only
  one of the two releases, at full traffic.
- It copied a release command without running it or saying so.
- An API key could remove an environment's protection, and then promote without
  the approval that keys cannot give.

## Decision

1. **Work outlives the request.** A promotion, its rollback and a plain clone
   run detached from the request for up to 90 s. Clients wait two minutes. The
   edge ends a request at about 100 s, and the same idempotency key then reads
   the result.
2. **A resume knows its own releases.** The identity of a resumed direct
   promotion is computed with the releases it replaced, not with its own.
3. **An interrupted promotion can be undone.** A promotion without a health
   policy that has been `running` for two minutes without an update has no
   request behind it. A rollback marks it failed and continues. A rolled back
   promotion cannot be resumed.
4. **One at a time per target.** A second promotion into an environment is
   refused while one runs, and a preview is blocked while an earlier one is
   unfinished.
5. **A release graph only where it works.** Without a release set in the target,
   a promotion goes direct when the source release set is an unpinned clone's,
   or when production serves from the `default` scope. A target that has a
   release set always gets a new one.
6. **A rollout in the target blocks.** Finish or abort it first.
7. **A skipped release command is accepted, never silent.** The preview lists
   the services, and the promotion is refused without `skip_release_command`.
8. **A person removes protection.** Turning `protected` off follows the same
   rule as approving: not with an API key, deploy token or agent key.
9. **Limits and honest answers.** A project has at most 50 environments, not
   counting branches (`ProjectEnvironmentsMax`). A plain clone lists what it
   did not copy, and `GET .../environments/{environment}?include=deletion`
   lists the databases and buckets a delete removes, from the delete's own plan.

## Consequences

- Automation that unprotects an environment with an API key gets 403. That is
  the purpose of the change.
- A script that promotes a service with a release command must run the command
  and pass `--skip-release-command`.
- A direct promotion is still not atomic across services. Release sets are the
  atomic path.
- The tiers do not change here. Beta needs a release, a production journey and
  an owner decision.

## Amendment 1 (2026-12-29): resume from the record

Decision 2 let only the caller that still held the `promotion_token` and the
idempotency key resume. The CLI derives its key from the token and keeps
neither, so an interrupted CLI promotion could only be rolled back.

`POST .../promotions/{promotion}/resume` (`gregale environment resume`)
finishes a promotion from its stored record. It rebuilds the plan and requires
the promotion hash that was admitted, so a changed release, configuration or
backup policy refuses it. A target that needs an approval had it consumed at
admission, for the same identity, so a resume asks for none. It is refused
while the promotion may still be running (two minutes without a checkpoint),
after a rollback, and for a promotion with a health policy, which the health
worker finishes. Resuming a succeeded promotion returns it.
