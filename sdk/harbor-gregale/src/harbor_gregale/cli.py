"""harbor-gregale: cards for RL environments and for agents scored on them."""

from __future__ import annotations

import argparse
import asyncio
import fnmatch
import sys
from datetime import datetime
from pathlib import Path
from typing import Any, Dict, List, Optional

from . import cards

GREGALE = "gregale"


def main(argv: Optional[List[str]] = None) -> int:
    args = _parser().parse_args(argv)
    try:
        return args.run(args)
    except cards.CardError as err:
        print(f"harbor-gregale: {err}", file=sys.stderr)
        return 1


def _parser() -> argparse.ArgumentParser:
    top = argparse.ArgumentParser(prog="harbor-gregale")
    card = top.add_subparsers(required=True, metavar="card").add_parser("card", help="Describe an RL environment, check its rewards, and score agents on it")
    sub = card.add_subparsers(required=True, metavar="command")

    def command(name: str, run, help: str) -> argparse.ArgumentParser:
        p = sub.add_parser(name, help=help, description=help)
        p.add_argument("dir", type=Path, help="A Harbor task, or a folder of tasks")
        p.set_defaults(run=run)
        return p

    p = command("write", _write, "Write environment-card.json and the README's tags and table")
    p.add_argument("--name")
    p.add_argument("--description")
    p.add_argument("--license")
    p.add_argument("--url", help="Where the environment is published")

    p = command("check", _check, "Run each task's own solution and an agent that does nothing, and put both rewards on the card")
    p.add_argument("--env", default=GREGALE, choices=[GREGALE, "docker"], help="Where the trials run (default: gregale)")
    p.add_argument("--task", action="append", metavar="GLOB", help="Only tasks with these names")
    p.add_argument("--again", action="store_true", help="Also run tasks that already have a baseline")
    p.add_argument("--samples", type=_positive, default=1, help="Trials per task and agent; more of them find rewards that vary")
    p.add_argument("--concurrent", type=_positive, default=2, help="Trials at once")
    p.add_argument("--reward-key", help="Which reward counts, when the verifier returns several")
    p.add_argument("--ek", action="append", default=[], metavar="NAME=VALUE", help="An option of the Gregale environment")
    p.add_argument("--jobs-dir", type=Path, default=Path("jobs"), help="Where Harbor keeps the trials")
    p.add_argument("-y", "--yes", action="store_true", help="Start without asking")

    command("verify", _verify, "Exit 1 unless the card matches the tasks and every task has a baseline that works. Runs nothing")

    p = command("score", _score, "Put an agent's score on its card, from the trials of finished Harbor jobs")
    p.add_argument("job", type=Path, nargs="+", help="A Harbor job's folder")
    p.add_argument("--agent", help="Which agent, when the jobs ran several")
    p.add_argument("--model", help="Which model, when the jobs ran several")
    p.add_argument("-o", "--output", type=Path, default=Path(cards.AGENT_CARD))
    return top


def _positive(text: str) -> int:
    value = int(text)
    if value < 1:
        raise argparse.ArgumentTypeError("must be 1 or more")
    return value


def _safe(text: object) -> str:
    """Text from a dataset, without what a terminal would act on."""
    return "".join(c if c.isprintable() else " " for c in str(text))


def _n(count: int, noun: str) -> str:
    return f"{count} {noun}" + ("" if count == 1 else "s")


def _refresh(args: argparse.Namespace) -> cards.EnvironmentCard:
    cards.task_dirs(args.dir)
    cards.tag_single_task(args.dir)
    return cards.describe(args.dir, cards.load_environment_card(args.dir))


def _write(args: argparse.Namespace) -> int:
    card = _refresh(args)
    for field in ("name", "description", "license", "url"):
        if getattr(args, field) is not None:
            setattr(card, field, getattr(args, field))
    cards.write_environment_card(args.dir, card)
    refused = [t for t in card.tasks if not t.gregale.runs]
    print(f"Wrote {args.dir / cards.ENVIRONMENT_CARD}: {_n(len(card.tasks), 'task')}, {len(card.tasks) - len(refused)} of them ready for Gregale without extra options.")
    for t in refused[:10]:
        print(f"  {_safe(t.name)}: {_safe(t.gregale.reason)}")
    if len(refused) > 10:
        print(f"  and {len(refused) - 10} more")
    unchecked = sum(t.baseline is None for t in card.tasks)
    if unchecked:
        print(f"{_n(unchecked, 'task')} without a baseline. Next: harbor-gregale card check {args.dir}")
    return 0


def _options(pairs: List[str]) -> Dict[str, Any]:
    from harbor.cli.utils import parse_kwargs

    try:
        return parse_kwargs(pairs)
    except ValueError as err:
        raise cards.CardError(str(err)) from err


def _check(args: argparse.Namespace) -> int:
    if args.ek and args.env != GREGALE:
        raise cards.CardError("--ek is for --env gregale.")
    options = _options(args.ek)
    card = _refresh(args)
    if args.reward_key and args.reward_key != card.reward_key:
        # Baselines read from another key are not comparable.
        card.reward_key = args.reward_key
        for t in card.tasks:
            t.baseline = None
    dirs = dict(zip((t.name for t in card.tasks), cards.task_dirs(args.dir)))
    chosen = [t for t in card.tasks if not args.task or any(fnmatch.fnmatch(t.name, g) for g in args.task)]
    if not chosen:
        raise cards.CardError("No task has such a name.")
    chosen = [t for t in chosen if args.again or t.baseline is None]
    if not chosen:
        cards.write_environment_card(args.dir, card)
        print("Every task already has a baseline of its current version. Use --again to run them anyway.")
        return _report(card, {})
    trials = len(chosen) * 2 * args.samples
    print(f"{_n(len(chosen), 'task')}, {trials} trials on {args.env}." + (" Sandbox time counts toward your plan." if args.env == GREGALE else ""))
    if args.env == GREGALE and not args.yes and not _confirmed():
        raise cards.CardError("Nothing ran. Pass --yes to start without asking.")
    job_dir = asyncio.run(_run_job(args, [dirs[t.name] for t in chosen], options))
    problems = cards.record_baselines(card, cards.read_trials(job_dir), args.samples, args.env)
    for t in chosen:
        if t.baseline is None:
            problems.setdefault(t.name, "None of its trials ran this version of the task. Did it change during the check?")
    cards.write_environment_card(args.dir, card)
    print(f"\nTrials: {job_dir}")
    return _report(card, problems)


def _confirmed() -> bool:
    if not sys.stdin.isatty():
        return False
    return input("Start? [y/N] ").strip().lower() in ("y", "yes")


async def _run_job(args: argparse.Namespace, tasks: List[Path], options: Dict[str, Any]) -> Path:
    from harbor.job import Job
    from harbor.models.job.config import JobConfig
    from harbor.models.trial.config import AgentConfig, EnvironmentConfig, TaskConfig

    where = {"import_path": "harbor_gregale:GregaleEnvironment", "kwargs": options} if args.env == GREGALE else {"type": args.env}
    job = await Job.create(
        JobConfig(
            job_name="card-check-" + datetime.now().strftime("%Y%m%d-%H%M%S-%f"),
            jobs_dir=args.jobs_dir,
            n_samples=args.samples,
            n_concurrent_trials=args.concurrent,
            environment=EnvironmentConfig(**where),
            agents=[AgentConfig(name=cards.REFERENCE), AgentConfig(name=cards.NOTHING)],
            tasks=[TaskConfig(path=path) for path in tasks],
        )
    )
    await job.run()
    return Path(job.job_dir)


def _broken(card: cards.EnvironmentCard) -> Dict[str, str]:
    return {t.name: "The solution does not earn more than doing nothing." for t in card.tasks if t.baseline and not t.baseline.separates}


def _report(card: cards.EnvironmentCard, problems: Dict[str, str]) -> int:
    problems = {**_broken(card), **problems}
    good = sum(1 for t in card.tasks if t.baseline and t.baseline.separates)
    print(f"The solution beats doing nothing in {good} of {_n(len(card.tasks), 'task')}.")
    for name, problem in problems.items():
        print(f"  {_safe(name)}: {_safe(problem)}")
    return 1 if problems else 0


def _verify(args: argparse.Namespace) -> int:
    old = cards.load_environment_card(args.dir)
    if old is None:
        raise cards.CardError(f"{args.dir} has no {cards.ENVIRONMENT_CARD}. Write one with: harbor-gregale card write {args.dir}")
    now = cards.describe(args.dir, old)
    if now != old:
        was = {t.name: t.digest for t in old.tasks}
        is_ = {t.name: t.digest for t in now.tasks}
        changed = sorted(n for n in was.keys() | is_.keys() if was.get(n) != is_.get(n))
        what = f"changed tasks: {', '.join(_safe(n) for n in changed[:10])}" if changed else "the generated fields differ"
        raise cards.CardError(f"The card is out of date ({what}). Run: harbor-gregale card write {args.dir}")
    unchecked = {t.name: "It has no baseline." for t in now.tasks if t.baseline is None}
    return _report(now, unchecked)


def _score(args: argparse.Namespace) -> int:
    card = cards.load_environment_card(args.dir)
    if card is None:
        raise cards.CardError(f"{args.dir} has no {cards.ENVIRONMENT_CARD}. Write one with: harbor-gregale card write {args.dir}")
    trials = cards.pick_agent([t for job in dict.fromkeys(p.resolve() for p in args.job) for t in cards.read_trials(job)], args.agent, args.model)
    new, other = cards.score(card, trials)
    agent_card = cards.add_score(cards.load_agent_card(args.output), trials[0].agent, new)
    cards.save(args.output, cards.dump(agent_card))
    print(f"{_safe(agent_card.agent.name)} earns {cards.number(new.reward)} on {_safe(card.name)}: {new.tasks_scored} of {_n(new.tasks_total, 'task')}, {_n(new.trials, 'trial')}.")
    if new.reference is not None:
        print(f"On the same tasks the solution earns {cards.number(new.reference)} and doing nothing {cards.number(new.nothing)}.")
    if new.trials_without_reward:
        print(f"Not in the score: {_n(new.trials_without_reward, 'trial')} without a valid reward.")
    if other:
        print(f"Left out: {_n(other, 'trial')} of other tasks, or of other versions of these.")
    if new.changed_settings:
        print(f"The run changed {', '.join(new.changed_settings)}, so it does not compare with a plain run.")
    print(f"Wrote {args.output}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
