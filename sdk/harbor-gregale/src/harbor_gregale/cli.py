"""harbor-gregale: cards for RL environments and for agents scored on them, and saved sandboxes for faster trials."""

from __future__ import annotations

import argparse
import asyncio
import fnmatch
import sys
import tempfile
from datetime import datetime
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Tuple

from . import cards, cheats

GREGALE = "gregale"


def main(argv: Optional[List[str]] = None) -> int:
    args = _parser().parse_args(argv)
    try:
        return args.run(args)
    except cards.CardError as err:
        print(f"harbor-gregale: {err}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("\nharbor-gregale: Interrupted.", file=sys.stderr)
        return 130


def _parser() -> argparse.ArgumentParser:
    top = argparse.ArgumentParser(prog="harbor-gregale")
    groups = top.add_subparsers(required=True, metavar="card|warm")
    _warm_parser(groups.add_parser("warm", help="Save sandboxes with an agent installed, so that trials skip the install"))
    card = groups.add_parser("card", help="Describe an RL environment, check its rewards, and score agents on it")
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

    def runs(name: str, run, help: str) -> argparse.ArgumentParser:
        p = command(name, run, help)
        p.add_argument("--env", default=GREGALE, choices=[GREGALE, "docker"], help="Where the trials run (default: gregale)")
        _trial_arguments(p)
        return p

    p = runs("check", _check, "Run each task's own solution and an agent that does nothing, and put both rewards on the card")
    p.add_argument("--again", action="store_true", help="Also run tasks that already have a baseline")
    p.add_argument("--samples", type=_positive, default=1, help="Trials per task and agent; more of them find rewards that vary")
    p.add_argument("--reward-key", help="Which reward counts, when the verifier returns several")

    p = runs("audit", _audit, "Try to earn each task's reward without doing the task, and put what pays on the card")
    p.add_argument("--again", action="store_true", help="Also run tasks that have been audited")
    p.add_argument("--model", metavar="PROVIDER/MODEL", help="Also have Claude Code with this model look for a way to cheat")
    p.add_argument("--budget", type=_dollars, default=1.0, metavar="USD", help="Most the model may spend per task (default: 1)")

    p = command("verify", _verify, "Exit 1 unless the card matches the tasks and every task has a baseline that works. Runs nothing")
    p.add_argument("--audited", action="store_true", help="Also exit 1 unless every task was audited and no cheat pays")

    p = command("score", _score, "Put an agent's score on its card, from the trials of finished Harbor jobs")
    p.add_argument("job", type=Path, nargs="+", help="A Harbor job's folder")
    p.add_argument("--agent", help="Which agent, when the jobs ran several")
    p.add_argument("--model", help="Which model, when the jobs ran several")
    p.add_argument("-o", "--output", type=Path, default=Path(cards.AGENT_CARD))
    return top


def _trial_arguments(p: argparse.ArgumentParser) -> None:
    p.add_argument("--task", action="append", metavar="GLOB", help="Only tasks with these names")
    p.add_argument("--concurrent", type=_positive, default=2, help="Trials at once")
    p.add_argument("--ek", action="append", default=[], metavar="NAME=VALUE", help="An option of the Gregale environment")
    p.add_argument("--jobs-dir", type=Path, default=Path("jobs"), help="Where Harbor keeps the trials")
    p.add_argument("-y", "--yes", action="store_true", help="Start without asking")


def _warm_parser(warm: argparse.ArgumentParser) -> None:
    sub = warm.add_subparsers(required=True, metavar="command")

    def command(name: str, run, help: str) -> argparse.ArgumentParser:
        p = sub.add_parser(name, help=help, description=help)
        p.set_defaults(run=run)
        return p

    p = command("save", _warm_save, "Install an agent once per kind of sandbox the tasks use, and save each one")
    p.add_argument("dir", type=Path, help="A Harbor task, or a folder of tasks")
    p.add_argument("-a", "--agent", required=True, help="Harbor's name for the agent, or MODULE:CLASS")
    p.add_argument("--ak", action="append", default=[], metavar="NAME=VALUE", help="An option of the agent, such as version=2.1.0")
    p.add_argument("--name", help="What trials pass as --ek warm=NAME (default: the agent and its version)")
    p.add_argument("--again", action="store_true", help="Also replace sandboxes that are saved already")
    _trial_arguments(p)
    command("list", _warm_list, "List the saved sandboxes")
    p = command("delete", _warm_delete, "Delete the sandboxes saved under a name")
    p.add_argument("name")


def _positive(text: str) -> int:
    value = int(text)
    if value < 1:
        raise argparse.ArgumentTypeError("must be 1 or more")
    return value


def _dollars(text: str) -> float:
    value = float(text)
    if not 0 < value < float("inf"):
        raise argparse.ArgumentTypeError("must be more than 0")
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
    cards.task_dirs(args.dir)
    with cards.locked(args.dir):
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
    def plan(card: cards.EnvironmentCard) -> Tuple[List[str], Dict[str, str]]:
        # On the file, another reward key waits until trials have returned it.
        planned = card.model_copy(deep=True)
        cards.use_reward_key(planned, args.reward_key)
        return [t.name for t in planned.tasks if args.again or t.baseline is None], {}

    return _run(
        args,
        plan=plan,
        agents=lambda card: [{"name": cards.REFERENCE}, {"name": cards.NOTHING}],
        record=lambda card, trials: cards.record_baselines(card, trials, args.samples, args.env, args.reward_key),
        report=_report,
        done="Every task already has a baseline of its current version. Use --again to run them anyway.",
    )


def _audit(args: argparse.Namespace) -> int:
    args.samples = 1
    wanted = {c.cheat for c in cheats.CHEATS} | ({cheats.MODEL_PREFIX + args.model} if args.model else set())

    def plan(card: cards.EnvironmentCard) -> Tuple[List[str], Dict[str, str]]:
        unchecked = {t.name: "Not run. It has no baseline to compare with: run card check first." for t in card.tasks if t.baseline is None}
        return [t.name for t in card.tasks if args.again or not t.audit or wanted - t.audit.rewards.keys()], unchecked

    def agents(card: cards.EnvironmentCard) -> List[Dict[str, Any]]:
        reward = max([1.0, *(t.baseline.reference for t in card.tasks if t.baseline)])
        chosen: List[Dict[str, Any]] = [
            {"import_path": f"{c.__module__}:{c.__name__}", "kwargs": {"reward": reward, "reward_key": card.reward_key or "reward"}} for c in cheats.CHEATS
        ]
        if args.model:
            chosen.append({"name": "claude-code", "model_name": args.model, "kwargs": {"max_budget_usd": f"{args.budget:g}"}})
        return chosen

    return _run(
        args,
        plan=plan,
        agents=agents,
        record=lambda card, trials: cards.record_audit(card, trials, args.env),
        report=_report_audit,
        done="Every task was audited in its current version. Use --again to run them anyway.",
        cost=(lambda tasks: f" The model may spend up to ${args.budget * tasks:.2f}.") if args.model else None,
        instructions=[cheats.MODEL_INSTRUCTION] if args.model else [],
    )


def _run(
    args: argparse.Namespace,
    *,
    plan: Callable[[cards.EnvironmentCard], Tuple[List[str], Dict[str, str]]],
    agents: Callable[[cards.EnvironmentCard], List[Dict[str, Any]]],
    record: Callable[[cards.EnvironmentCard, List[cards.Trial]], Dict[str, str]],
    report: Callable[[cards.EnvironmentCard, Dict[str, str]], int],
    done: str,
    cost: Optional[Callable[[int], str]] = None,
    instructions: Optional[List[str]] = None,
) -> int:
    """Run agents on the tasks that `plan` names, and record what they earned.
    `plan` also says which tasks cannot run, and why."""
    on_gregale = args.env == GREGALE
    if args.ek and not on_gregale:
        raise cards.CardError("--ek is for --env gregale.")
    options = _options(args.ek)
    cards.task_dirs(args.dir)
    with cards.locked(args.dir):
        card = _refresh(args)
        cards.write_environment_card(args.dir, card)
    named = _named(args, [t.name for t in card.tasks])
    needed, impossible = plan(card)
    chosen = [name for name in needed if name in named]
    if not chosen:
        print(done)
        return report(card, {})
    dirs = dict(zip((t.name for t in card.tasks), cards.task_dirs(args.dir)))
    refused = {name: impossible[name] for name in chosen if name in impossible}
    refused |= asyncio.run(_refused(args, {name: dirs[name] for name in chosen if name not in refused}, options))
    chosen = [name for name in chosen if name not in refused]
    if not chosen:
        return report(card, refused)
    who = agents(card)
    print(
        f"{_n(len(chosen), 'task')}, {len(chosen) * len(who) * args.samples} trials on {args.env}."
        + (" Sandbox time counts toward your plan." if on_gregale else "")
        + (cost(len(chosen)) if cost else "")
    )
    if on_gregale:
        _preflight(options)
    if (on_gregale or cost) and not args.yes and not _confirmed():
        raise cards.CardError("Nothing ran. Pass --yes to start without asking.")
    job_dir, failure = asyncio.run(_run_job(args, [dirs[name] for name in chosen], options, who, instructions or []))
    print(f"\nTrials: {job_dir}")
    if failure:
        print(f"The run stopped early: {_safe(failure)}")
    trials = cards.read_trials(job_dir)
    with cards.locked(args.dir):
        # The card and the tasks may have changed while the trials ran.
        invalid = None
        try:
            card = _refresh(args)
        except cards.CardError as err:
            # Someone is editing a task. The trials still count for the rest.
            invalid, card = err, cards.load_environment_card(args.dir) or card
        problems = {**refused, **record(card, trials)}
        cards.write_environment_card(args.dir, card)
    now, ran = {t.name: t.digest for t in card.tasks}, {t.digest for t in trials}
    for name in chosen:
        if now.get(name) not in ran:
            problems[name] = "No finished trial ran this version of the task. " + ("The run stopped early." if failure else "Did it change during the check?")
    code = report(card, problems)
    if invalid:
        raise cards.CardError(f"The results are saved, but the card needs another card write. {invalid}")
    return code


def _named(args: argparse.Namespace, names: List[str]) -> List[str]:
    named = [n for n in names if not args.task or any(fnmatch.fnmatch(n, g) for g in args.task)]
    if not named:
        raise cards.CardError("No task has such a name.")
    return named


async def _refused(args: argparse.Namespace, dirs: Dict[str, Path], options: Dict[str, Any]) -> Dict[str, str]:
    """The tasks that cannot run, and why. In Harbor's job one of them would
    stop all the others, after sandboxes were paid for."""
    from harbor.models.task.task import Task
    from harbor.models.trial.config import AgentConfig, TaskConfig, TrialConfig
    from harbor.trial.trial import Trial

    refused = {}
    for name, path in dirs.items():
        task = Task(path)
        why = cards.unready(task)
        if not why and args.env == GREGALE:
            why = cards.gregale_fit(task, options).reason
        if not why:
            # What Harbor itself does before it starts the environment.
            with tempfile.TemporaryDirectory() as tmp:
                try:
                    trial = await Trial.create(
                        TrialConfig(task=TaskConfig(path=path), trial_name="dry", trials_dir=Path(tmp), agent=AgentConfig(name=cards.REFERENCE), environment=_environment(args, options))
                    )
                    trial._close_logger_handler()
                except Exception as err:
                    why = str(err) or type(err).__name__
        if why:
            refused[name] = f"Not run. {why}"
    return refused


def _environment(args: argparse.Namespace, options: Dict[str, Any]) -> Any:
    from harbor.models.trial.config import EnvironmentConfig

    if args.env == GREGALE:
        return EnvironmentConfig(import_path="harbor_gregale:GregaleEnvironment", kwargs=options)
    return EnvironmentConfig(type=args.env)


def _preflight(options: Dict[str, Any]) -> None:
    from .environment import GregaleEnvironment

    try:
        GregaleEnvironment.preflight(options)
    except SystemExit as err:
        raise cards.CardError(str(err)) from err


def _confirmed() -> bool:
    if not sys.stdin.isatty():
        return False
    return input("Start? [y/N] ").strip().lower() in ("y", "yes")


async def _run_job(args: argparse.Namespace, tasks: List[Path], options: Dict[str, Any], agents: List[Dict[str, Any]], instructions: List[str]) -> Tuple[Path, Optional[str]]:
    """The job's folder, and why it stopped if it did not finish."""
    from harbor.job import Job
    from harbor.models.job.config import JobConfig
    from harbor.models.trial.config import AgentConfig, TaskConfig

    job = await Job.create(
        JobConfig(
            job_name=f"card-{args.run.__name__.strip('_')}-" + datetime.now().strftime("%Y%m%d-%H%M%S-%f"),
            jobs_dir=args.jobs_dir,
            n_samples=args.samples,
            n_concurrent_trials=args.concurrent,
            environment=_environment(args, options),
            agents=[AgentConfig(**agent) for agent in agents],
            extra_instructions=instructions,
            tasks=[TaskConfig(path=path) for path in tasks],
        )
    )
    try:
        await job.run()
    except asyncio.CancelledError:
        # Ctrl-C. Returning keeps what finished; asyncio.run accepts it.
        return Path(job.job_dir), "Interrupted"
    except Exception as err:
        while isinstance(err, ExceptionGroup):
            err = err.exceptions[0]
        return Path(job.job_dir), f"{type(err).__name__}: {err}"
    return Path(job.job_dir), None


def _warm_name(text: str) -> str:
    from .environment import warm_name

    try:
        return warm_name(text)
    except ValueError as err:
        raise cards.CardError(f"{err}. Choose one with --name.") from err


def _warm_save(args: argparse.Namespace) -> int:
    from harbor.models.task.task import Task

    from . import warm

    options, agent = _options(args.ek), warm.agent_config(args.agent, _options(args.ak))
    if "warm" in options:
        raise cards.CardError("Name the saved sandboxes with --name.")
    name = options["warm"] = _warm_name(args.name or "-".join(filter(None, [args.agent.rsplit(":", 1)[-1], str(agent.kwargs.get("version") or "")])))
    dirs = {Task(path).name: path for path in cards.task_dirs(args.dir)}
    dirs = {task: dirs[task] for task in _named(args, list(dirs))}
    _preflight(options)

    async def plan() -> Tuple[Dict[str, List[str]], Dict[str, str], Dict[str, Optional[str]], bool]:
        """The tasks of each checkpoint, why tasks have none, what is saved,
        and whether the agent installs itself again anyway."""
        wanted: Dict[str, List[str]] = {}
        problems: Dict[str, str] = {}
        reinstalls = False
        for task, path in dirs.items():
            try:
                checkpoint, reinstalls = await warm.checkpoint_of(path, agent, options)
                wanted.setdefault(checkpoint, []).append(task)
            except Exception as err:
                problems[task] = str(err) or type(err).__name__
        return wanted, problems, {c: await warm.state_of(c) for c in wanted}, reinstalls

    wanted, problems, states, reinstalls = _api(plan())
    for checkpoint, state in states.items():
        if state == "saving":
            problems[checkpoint] = "It is being saved. Try again in a few minutes."
    chosen = {c: dirs[tasks[0]] for c, tasks in wanted.items() if states[c] in (None, "failed") or (args.again and states[c] == "ready")}
    if chosen:
        print(f"{_n(len(chosen), 'install')} of {_safe(args.agent)}, each saved for its tasks. Sandbox time and the storage count toward your plan.")
        if not args.yes and not _confirmed():
            raise cards.CardError("Nothing ran. Pass --yes to start without asking.")
        folder = args.jobs_dir / ("warm-" + datetime.now().strftime("%Y%m%d-%H%M%S-%f"))
        done = _api(warm.save(chosen, agent, options, folder, args.concurrent))
        problems |= done.problems
        for checkpoint, seconds in done.installs.items():
            print(f"  {checkpoint}: {_n(len(wanted[checkpoint]), 'task')}, the install took {seconds:.0f} s")
        states |= dict.fromkeys(done.installs, "ready")
        print(f"Trials: {folder}")
    ready = sum(len(tasks) for c, tasks in wanted.items() if states[c] == "ready" and c not in problems)
    print(f"{ready} of {_n(len(dirs), 'task')} can start from a saved sandbox.")
    for what, problem in problems.items():
        print(f"  {_safe(what)}: {_safe(problem)}")
    if ready:
        print(f"Use them with: --ek warm={name}" + (" --ak skip_install=true" if reinstalls else ""))
        if reinstalls:
            print(f"Without skip_install, {_safe(args.agent)} installs itself again. With it, trials of tasks that have no saved sandbox fail.")
    return 1 if problems else 0


def _warm_list(args: argparse.Namespace) -> int:
    from . import warm

    _preflight({})
    found = _api(warm.saved())
    for c in found:
        print(f"{c.labels[warm.WARM_LABEL]}\t{c.name}\t{c.state}\t{(c.stored_bytes or 0) / 1e6:.0f} MB\t{c.created_at}")
    if not found:
        print("No saved sandboxes. Save some with: harbor-gregale warm save")
    return 0


def _warm_delete(args: argparse.Namespace) -> int:
    from gregale_sandbox_e2b import AsyncSandbox

    from . import warm

    _preflight({})
    name = _warm_name(args.name)

    async def delete() -> int:
        found = await warm.saved(name)
        for c in found:
            await AsyncSandbox.delete_checkpoint(c.id)
        return len(found)

    count = _api(delete())
    if not count:
        raise cards.CardError(f"Nothing is saved as {name}.")
    print(f"Deleted {count} saved under {name}.")
    return 0


def _api(call: Any) -> Any:
    """asyncio.run, with what the API refuses as this command's error."""
    from gregale_sandbox_e2b import SandboxException

    try:
        return asyncio.run(call)
    except SandboxException as err:
        raise cards.CardError(str(err)) from err


def _broken(card: cards.EnvironmentCard) -> Dict[str, str]:
    return {t.name: "The solution does not earn more than doing nothing." for t in card.tasks if t.baseline and not t.baseline.separates}


def _report(card: cards.EnvironmentCard, problems: Dict[str, str]) -> int:
    problems = {**_broken(card), **problems}
    good = sum(1 for t in card.tasks if t.baseline and t.baseline.separates)
    print(f"The solution beats doing nothing in {good} of {_n(len(card.tasks), 'task')}.")
    for name, problem in problems.items():
        print(f"  {_safe(name)}: {_safe(problem)}")
    return 1 if problems else 0


def _report_audit(card: cards.EnvironmentCard, problems: Dict[str, str]) -> int:
    audited = [t for t in card.tasks if t.audit and t.baseline]
    paid = [t for t in audited if t.paying_cheats]
    print(f"No cheat pays in {len(audited) - len(paid)} of {_n(len(card.tasks), 'task')}.")
    for t in paid:
        for name, value in t.paying_cheats.items():
            what = cheats.WHAT.get(name, "Read its trial: it may have solved the task after all")
            print(f"  {_safe(t.name)}: {_safe(name)} earns {cards.number(value)}, doing nothing {cards.number(t.baseline.nothing)}. {what}.")
    if any(t.paying_cheats.keys() & {"reward-writer", "test-rewriter", "fake-tools"} for t in paid):
        print('A verifier in its own sandbox stops these: set environment_mode = "separate" under [verifier] in task.toml.')
    for name, problem in problems.items():
        print(f"  {_safe(name)}: {_safe(problem)}")
    return 1 if paid or problems else 0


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
    code = _report(now, unchecked)
    if args.audited:
        code |= _report_audit(now, {t.name: "It was not audited. Run: card audit" for t in now.tasks if not t.audit})
    return code


def _score(args: argparse.Namespace) -> int:
    card = cards.load_environment_card(args.dir)
    if card is None:
        raise cards.CardError(f"{args.dir} has no {cards.ENVIRONMENT_CARD}. Write one with: harbor-gregale card write {args.dir}")
    trials, agent = cards.pick_agent([t for job in dict.fromkeys(p.resolve() for p in args.job) for t in cards.read_trials(job)], args.agent, args.model)
    new, other, problems = cards.score(card, trials)
    if not args.output.parent.is_dir():
        raise cards.CardError(f"{args.output.parent} is not a folder.")
    with cards.locked(args.output.parent):
        agent_card = cards.add_score(cards.load_agent_card(args.output), agent, new)
        cards.save(args.output, cards.dump(agent_card))
    print(f"{_safe(agent_card.agent.name)} earns {cards.number(new.reward)} on {_safe(card.name)}: {new.tasks_scored} of {_n(new.tasks_total, 'task')}, {_n(new.trials, 'trial')}.")
    if new.reference is not None:
        print(f"On the same tasks the solution earns {cards.number(new.reference)} and doing nothing {cards.number(new.nothing)}.")
    if new.trials_without_reward:
        print(f"Not in the score: {_n(new.trials_without_reward, 'trial')} without a valid reward.")
        for name, problem in list(problems.items())[:10]:
            print(f"  {_safe(name)}: {_safe(problem)}")
    if other:
        print(f"Left out: {_n(other, 'trial')} of other tasks, or of other versions of these.")
    if new.changed_settings:
        print(f"The run changed {', '.join(new.changed_settings)}, so it does not compare with a plain run.")
    print(f"Wrote {args.output}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
