# Fix apps stopped at the spend cap (402 admission_refused)

If your apps stopped and requests get `402 admission_refused`, the month's
overage has reached your spend cap. Nothing is deleted. Raise the cap, or
wait for the next month, and everything wakes again.

## Confirm it is the cap

The 402 problem body carries the month's observed overage and the cap.
Gregale also emails the account the first time in a month the cap stops your
workloads. Check where you are:

```sh
gregale billing spend-cap      # the current cap
gregale billing usage          # this month's usage
```

A cap of 0 counts as reached at once, so every workload stops even within
the included allowance. If someone set it to 0 as a pause switch, that is why.

## Start again

Raise the cap. The amount is in cents:

```sh
gregale billing spend-cap 5000     # $50.00 of overage this month
```

Workloads wake on the next request or scheduler tick. You don't need to
redeploy. Raising the cap needs an `admin`-scoped credential and MFA; a
deploy key in CI cannot raise it.

Each paid plan has a highest cap: Hobby $75, Pro $200, Scale $1,000. Ask
support for more. An organization that owns its resources has its own cap,
which its owner sets with `POST /v1/orgs/{slug}/overage-cap`. Its apps stop
at the organization's cap, not at the cap of the member who created them.

## What waited, and what happens to it

- Usage is billed exactly up to the cap. Raising the cap later does not bill
  the usage the cap excluded.
- Crons, delayed tasks, webhooks, async invocations and event deliveries
  waited without spending their retry attempts. Queued job tasks stayed
  queued.
- A cron that missed several runs runs once after the cap lifts; its
  `missed_runs` policy records what it missed.
- App tasks, release commands and command crons that had not started run
  once the cap lifts.
- Managed PostgreSQL databases stopped with their data kept, and start again
  too.

## Keep it from happening again

- Set a budget that alerts you below the cap, on Slack or PagerDuty; see
  [Get alerts before you reach a limit](cost-controls.md#get-alerts-before-you-reach-a-limit).
- Check what each app costs, and lower RAM or the maximum instance count of
  the expensive ones; see [Cost controls](cost-controls.md#keep-each-apps-compute-in-bounds).

## Related

- [Fix apps parked at the egress allowance](egress-allowance-reached.md)
- [Cost controls](cost-controls.md)
- [Billing](billing.md#spend-cap)
