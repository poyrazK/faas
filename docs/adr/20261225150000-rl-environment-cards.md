# ADR-20261225150000 · Cards for RL environments, and agent cards scored on them

- **Status:** proposed (owner decisions 2026-12-25)
- **Date:** 2026-12-25
- **Amends:** ADR-20261027090013 §12 (the Harbor adapter)

## Context

RL environments are shared as sets of tasks with a verifier. Someone choosing one
cannot see what it needs to run, or whether its reward means anything: a verifier
that also pays an agent that did nothing looks the same as a good one. An agent's
score has the same problem without the task version it was measured on.

The agent cards of `pkg/agentcard` describe how to call a deployed agent. They hold
no scores and are not changed here.

## Decision

The owner chose: both cards, linked; Harbor's task format; a file plus a command,
with no Gregale API, table or release switch; and baselines measured by running.

1. `harbor-gregale card write|check|verify|score` ships in the existing Python
   package. Harbor already parses and runs the tasks there; the Go CLI would need a
   second implementation of both.
2. `environment-card.json` lists each task with its needs, its fit for Gregale (the
   adapter's own refusal, not a second rule set) and a baseline: the reward of the
   task's solution (Harbor's `oracle`) and of doing nothing (`nop`). Over several
   samples it keeps the lowest and the highest respectively. A task whose solution
   does not earn more than doing nothing fails the check.
3. `agent-card.json` holds one agent and model with a score per environment, next to
   the baselines of the same tasks.
4. The link is Harbor's content digest of a task, which each trial's `lock.json`
   records. A task that changed loses its baseline, and trials of another version do
   not count in a score.
5. The README gets Hugging Face's `rl-environment` and `harbor` tags and a table
   between markers. Instructions, solutions and MCP addresses are not copied.

6. `card audit` (amendment 1, owner 2026-12-25) runs agents that try to earn a task's
   reward without doing it, as the user the task gives its agent, and records what each
   earned. Four are scripted, so results repeat and cost no model tokens; `--model` adds
   Claude Code with a budget per task. A cheat pays when it earns more than doing
   nothing. The scripts replace tools and run solutions they find, so they run only in a
   trial's sandbox: the unit tests, whose fake API runs commands on the developer's
   machine, use stand-ins, and the fake refuses the real ones.

7. `warm save` (amendment 2, owner 2026-12-25) runs Harbor's install-only trial once per
   distinct sandbox and saves the session as a checkpoint (ADR-20261209094558). With
   `--ek warm=NAME` a trial starts from it. Measured on 2026-12-25: Claude Code's setup
   went from 50 s to 2–4 s, mini-swe-agent's from 24 s to 2 s.
   - The checkpoint's name holds a digest of what shapes the sandbox, so an edited task
     misses it and starts cold. It can be slow, never wrong.
   - Only the `warm save` command saves, and only after a trial that ran no agent. An
     ordinary trial never does: its sandbox may hold a solved task.
   - A session takes its network from the checkpoint and cannot narrow it, so tasks with a
     restricted network always start cold. So do separate verifiers.
   - Tags are not resolved: a new image or template under the same name needs `--again`.

## Consequences

- A card is an unsigned file: a claim to rerun, not proof. Signed or hosted results
  would need a decision of their own.
- `check` costs two sandbox trials per task and sample, so it asks first.
- Rewards are read from the files of a finished Harbor job. A Harbor release that
  changes `lock.json` or `result.json` needs a change here; the package pins Harbor
  below 0.32.
- Other formats (verifiers, OpenEnv) are not read. verifiers environments run on Gregale
  through `verifiers-gregale` (ADR-20261027090013 §12), without cards.
