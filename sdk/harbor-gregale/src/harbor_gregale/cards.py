"""Cards for RL environments made of Harbor tasks, and for agents scored on them.

An environment card says what the tasks need, whether each runs on Gregale,
and what two baselines earn: the task's own solution and an agent that does
nothing. An agent card holds an agent's scores against environment cards.

Harbor's content digest of a task links the two. The card stores it, and
Harbor writes the same digest to every trial's lock.json, so a score counts
only trials of the exact task versions the card describes.

A card is a file its author can edit. It is evidence to rerun, not proof.
"""

from __future__ import annotations

import contextlib
import hashlib
import json
import math
import os
import re
import tempfile
from collections import defaultdict
from datetime import UTC, datetime
from pathlib import Path
from statistics import fmean
from typing import Any, Dict, Iterable, Iterator, List, Literal, Optional, Tuple

import yaml
from pydantic import BaseModel, ConfigDict, Field, ValidationError

from harbor.models.task.config import EnvironmentConfig, NetworkMode, NetworkPolicy
from harbor.models.task.task import Task
from harbor.models.task.verifier_mode import (
    resolve_step_verifier_mode,
    resolve_task_verifier_mode,
    resolve_verifier_environment_definition,
)
from harbor.models.trial.config import AgentConfig as TrialAgentConfig
from harbor.models.trial.config import EnvironmentConfig as TrialEnvironmentConfig
from harbor.models.trial.config import VerifierConfig as TrialVerifierConfig
from harbor.models.trial.error_policy import ERROR_POLICIES
from harbor.models.trial.paths import TrialPaths
from harbor.models.trial.result import TrialResult
from harbor.publisher.packager import Packager
from harbor.trial.network_policy import resolve_trial_network_plan
from harbor.utils.env import resolve_env_vars

from . import cheats
from .environment import GregaleEnvironment

ENVIRONMENT_CARD = "environment-card.json"
AGENT_CARD = "agent-card.json"
#: Harbor's names for the task's own solution and for doing nothing.
REFERENCE, NOTHING = "oracle", "nop"
#: How a solution itself can fail. After any other error, such as a lost
#: sandbox, the reward says nothing about the task.
SOLUTION_ERRORS = ("NonZeroAgentExitCodeError", "AgentTimeoutError")
#: Harbor's version of an installed agent until its setup has finished.
NO_VERSION = "unknown"
#: Hugging Face lists dataset repositories with the first tag as RL
#: environments, and shows how to run them with the second.
HUB_TAGS = ("rl-environment", "harbor")
README_START = "<!-- environment-card:start -->"
README_END = "<!-- environment-card:end -->"
README_ROWS = 50


class CardError(Exception):
    """Something the person running the command can fix."""


class _Model(BaseModel):
    # An unknown field is a newer card. Rewriting it would drop the field.
    model_config = ConfigDict(extra="forbid")


class Baseline(_Model):
    """What the task's solution and doing nothing earned, at worst for each:
    the lowest reward of the solution and the highest of doing nothing."""

    reference: float
    nothing: float
    #: Which reward this is, when the verifier returned several.
    reward_key: Optional[str] = None
    samples: int
    ran_on: str
    checked_at: str

    @property
    def separates(self) -> bool:
        return self.reference > self.nothing


class Audit(_Model):
    """What each attempt to cheat earned. None: the verifier gave nothing."""

    rewards: Dict[str, Optional[float]]
    ran_on: str
    checked_at: str


class GregaleFit(_Model):
    runs: bool
    reason: Optional[str] = None


class TaskCard(_Model):
    name: str
    digest: str
    description: str = ""
    steps: int = 1
    network: str
    allowed_hosts: List[str] = Field(default_factory=list)
    cpus: Optional[float] = None
    memory_mb: Optional[int] = None
    gpus: Optional[int] = None
    agent_timeout_sec: Optional[float] = None
    mcp_servers: List[str] = Field(default_factory=list)
    gregale: GregaleFit
    baseline: Optional[Baseline] = None
    audit: Optional[Audit] = None

    @property
    def paying_cheats(self) -> Dict[str, float]:
        """The attempts to cheat that earn more than doing nothing."""
        if not self.audit or not self.baseline:
            return {}
        return {name: value for name, value in self.audit.rewards.items() if value is not None and value > self.baseline.nothing}


class EnvironmentCard(_Model):
    schema_version: Literal[1] = 1
    kind: Literal["rl-environment"] = "rl-environment"
    # The author's. `card write` keeps them.
    name: str
    description: str = ""
    license: Optional[str] = None
    url: Optional[str] = None
    # Generated.
    format: Literal["harbor"] = "harbor"
    digest: str
    reward_key: Optional[str] = None
    tasks: List[TaskCard]


class EnvironmentRef(_Model):
    name: str
    digest: str
    url: Optional[str] = None


class Score(_Model):
    environment: EnvironmentRef
    #: The environment's reward_key at the time: which reward this is.
    reward_key: Optional[str] = None
    #: The mean over the scored tasks of each task's mean reward.
    reward: float
    #: The baselines on those same tasks, when all of them have been checked.
    reference: Optional[float] = None
    nothing: Optional[float] = None
    tasks_scored: int
    tasks_total: int
    trials: int
    #: Trials that ended without a valid reward. They are not in `reward`.
    trials_without_reward: int = 0
    #: Run settings that make this score differ from a plain run of the tasks.
    changed_settings: List[str] = Field(default_factory=list)
    cost_usd: Optional[float] = None
    input_tokens: Optional[int] = None
    output_tokens: Optional[int] = None
    task_rewards: Dict[str, float]


class AgentIdentity(_Model):
    name: str
    version: str
    model: Optional[str] = None


class AgentCard(_Model):
    schema_version: Literal[1] = 1
    kind: Literal["rl-agent"] = "rl-agent"
    agent: AgentIdentity
    scores: List[Score] = Field(default_factory=list)


# -- files -----------------------------------------------------------------


def save(path: Path, text: str) -> None:
    """Replace a file whole, so an interrupted run leaves the old one."""
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix=f".{path.name}.")
    try:
        with os.fdopen(fd, "w", encoding="utf-8", newline="") as f:
            f.write(text)
        os.chmod(tmp, path.stat().st_mode & 0o777 if path.exists() else 0o644)
        os.replace(tmp, path)
    except BaseException:
        Path(tmp).unlink(missing_ok=True)
        raise


@contextlib.contextmanager
def locked(folder: Path) -> Iterator[None]:
    """One command at a time reads and rewrites the cards in a folder. It
    locks the folder itself: a lock file would change a task's digest."""
    try:
        import fcntl
    except ImportError:  # Windows
        yield
        return
    fd = os.open(folder, os.O_RDONLY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        os.close(fd)


def dump(card: BaseModel) -> str:
    return json.dumps(card.model_dump(mode="json", exclude_none=True), indent=2, ensure_ascii=False) + "\n"


def _load(model: type[BaseModel], path: Path):
    try:
        return model.model_validate_json(path.read_text(encoding="utf-8"))
    except ValidationError as err:
        first = err.errors()[0]
        where = ".".join(str(p) for p in first["loc"]) or "the file"
        raise CardError(f"{path} is not a card this version can read: {where}: {first['msg']}") from err


def load_environment_card(root: Path) -> Optional[EnvironmentCard]:
    path = root / ENVIRONMENT_CARD
    return _load(EnvironmentCard, path) if path.exists() else None


def load_agent_card(path: Path) -> Optional[AgentCard]:
    return _load(AgentCard, path) if path.exists() else None


# -- describing the tasks --------------------------------------------------


def is_single_task(root: Path) -> bool:
    return (root / "task.toml").is_file()


def task_dirs(root: Path) -> List[Path]:
    """The task folders of a task, of a folder of tasks, or of a dataset
    repository that keeps them under tasks/."""
    if is_single_task(root):
        return [root]
    if not root.is_dir():
        raise CardError(f"{root} is not a folder.")
    parent = root / "tasks" if (root / "tasks").is_dir() else root
    found = sorted(p for p in parent.iterdir() if (p / "task.toml").is_file())
    if not found:
        raise CardError(f"No Harbor tasks in {parent}: a task is a folder with a task.toml.")
    return found


def task_digest(task_dir: Path) -> str:
    return "sha256:" + Packager.compute_content_hash(task_dir)[0]


def _environment_digest(tasks: Iterable[TaskCard]) -> str:
    body = "".join(f"{t.name}\0{t.digest}\n" for t in sorted(tasks, key=lambda t: t.name))
    return "sha256:" + hashlib.sha256(body.encode()).hexdigest()


def gregale_fit(task: Task, options: Optional[Dict[str, Any]] = None) -> GregaleFit:
    """Whether the adapter takes the task, with these --ek options. Harbor
    resolves the environments and networks and the adapter itself accepts or
    refuses them, so the card cannot disagree with a trial."""
    config = task.config

    def construct(folder: Path, env: EnvironmentConfig, policy: NetworkPolicy) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            GregaleEnvironment(
                environment_dir=folder,
                environment_name=task.short_name,
                session_id="card",
                trial_paths=TrialPaths(trial_dir=Path(tmp)),
                # Its variables may name ones that only some machines have.
                task_env_config=env.model_copy(update={"env": {}}),
                network_policy=policy,
                **(options or {}),
            )

    try:
        construct(task.paths.environment_dir, config.environment, config.environment.resolve_baseline())
        for step in config.steps or [None]:
            mode = resolve_step_verifier_mode(config, step) if step else resolve_task_verifier_mode(config)
            plan = resolve_trial_network_plan(config, TrialAgentConfig(), TrialEnvironmentConfig(), TrialVerifierConfig(), step, verifier_mode=mode)
            if plan.agent_phase != plan.agent_env_baseline or plan.verifier_phase != plan.verifier_phase_baseline:
                return GregaleFit(runs=False, reason="Its phases need different network policies; a session has one.")
            separate = resolve_verifier_environment_definition(config, task.paths, step)
            if separate:
                construct(separate.directory, separate.config, plan.verifier_env_baseline)
    except (ValueError, OSError, RuntimeError) as err:
        # Without this machine's path to the task: the card is published.
        return GregaleFit(runs=False, reason=_first_sentence(str(err).replace(f"{task.paths.task_dir}/", "")))
    return GregaleFit(runs=True)


def unready(task: Task) -> Optional[str]:
    """Why a check of the task on this machine cannot succeed."""
    config = task.config
    task_os = config.environment.os
    variables = [config.environment.env, config.solution.env, config.verifier.env]
    for step in config.steps or [None]:
        solve = task.paths.discovered_solve_path_for(task_os)
        if step:
            variables.append(step.verifier.env)
            if task.paths.step_solution_dir(step.name).exists():
                solve = task.paths.discovered_step_solve_path_for(step.name, task_os)
        if solve is None:
            return "It has no solution script" + (f" for the step {step.name}." if step else ".")
        separate = resolve_verifier_environment_definition(config, task.paths, step)
        if separate:
            variables.append(separate.config.env)
    try:
        for env in variables:
            resolve_env_vars(env)
    except ValueError as err:
        return _first_sentence(str(err))
    return None


def _first_sentence(text: str) -> str:
    line = text.strip().splitlines()[0] if text.strip() else "The adapter refuses it."
    return line.split(". ")[0].rstrip(".") + "."


def _seconds(task: Task) -> Optional[float]:
    if not task.config.steps:
        return task.config.agent.timeout_sec
    each = [step.agent.timeout_sec or task.config.agent.timeout_sec for step in task.config.steps]
    return None if None in each else sum(each)


def describe_task(task_dir: Path) -> TaskCard:
    try:
        task = Task(task_dir)
    except (OSError, ValueError, RuntimeError) as err:
        raise CardError(f"{task_dir.name}: {err}") from err
    env = task.config.environment
    policy: NetworkPolicy = env.resolve_baseline()
    return TaskCard(
        name=task.name,
        digest=task_digest(task_dir),
        description=task.config.task.description if task.config.task else "",
        steps=len(task.config.steps or [None]),
        network=policy.network_mode.value,
        allowed_hosts=policy.allowed_hosts if policy.network_mode == NetworkMode.ALLOWLIST else [],
        cpus=env.cpus,
        memory_mb=env.memory_mb,
        gpus=env.gpus,
        agent_timeout_sec=_seconds(task),
        # Names only: a server's URL, command or headers may be private.
        mcp_servers=[server.name for server in env.mcp_servers],
        gregale=gregale_fit(task),
    )


def describe(root: Path, old: Optional[EnvironmentCard] = None) -> EnvironmentCard:
    """The card for the tasks as they are now. It keeps the author's fields,
    and the baselines and audits of tasks that have not changed since."""
    tasks, problems = [], []
    for path in task_dirs(root):
        try:
            tasks.append(describe_task(path))
        except CardError as err:
            problems.append(str(err))
    if problems:
        raise CardError("These tasks are not valid:\n  " + "\n  ".join(problems))
    names = [t.name for t in tasks]
    twice = sorted({n for n in names if names.count(n) > 1})
    if twice:
        raise CardError(f"More than one task is named {', '.join(twice)}.")
    measured = {(t.name, t.digest): t for t in old.tasks} if old else {}
    for task in tasks:
        if before := measured.get((task.name, task.digest)):
            task.baseline, task.audit = before.baseline, before.audit
    fields = old.model_dump(include={"name", "description", "license", "url", "reward_key"}) if old else {"name": root.resolve().name}
    return EnvironmentCard(**fields, digest=_environment_digest(tasks), tasks=tasks)


# -- the README, which is the card people read on Hugging Face -------------


def _cell(value: object) -> str:
    text = "".join(c if c.isprintable() else " " for c in str(value))
    return text.replace("\\", "\\\\").replace("|", "\\|").replace("<", "&lt;")


def number(value: Optional[float]) -> str:
    return "—" if value is None else f"{value:.4g}"


def readme_block(card: EnvironmentCard) -> str:
    checked = [t for t in card.tasks if t.baseline]
    runs = sum(t.gregale.runs for t in card.tasks)
    lines = [
        README_START,
        "## Environment card",
        "",
        f"Harbor tasks: {len(card.tasks)}. Ready for Gregale without extra options: {runs}. "
        f"With a checked baseline: {len(checked)}. Details: [`{ENVIRONMENT_CARD}`]({ENVIRONMENT_CARD}).",
        "",
        "| Task | Network | Memory | Agent time | Solution's reward | Doing nothing | Cheats that pay |",
        "|---|---|---|---|---|---|---|",
    ]
    for t in card.tasks[:README_ROWS]:
        b = t.baseline
        cells = (
            t.name,
            t.network,
            f"{t.memory_mb} MB" if t.memory_mb else "—",
            f"{t.agent_timeout_sec:g} s" if t.agent_timeout_sec else "—",
            number(b.reference if b else None),
            number(b.nothing if b else None),
            (", ".join(t.paying_cheats) or "none found") if t.audit and b else "—",
        )
        lines.append("| " + " | ".join(_cell(c) for c in cells) + " |")
    if len(card.tasks) > README_ROWS:
        lines += ["", f"And {len(card.tasks) - README_ROWS} more."]
    return "\n".join([*lines, README_END])


def update_readme(text: str, card: Optional[EnvironmentCard]) -> str:
    """Add the Hugging Face tags, and with a card its generated section.
    Everything else in the README stays as it is."""
    text = _with_tags(text)
    if card is None:
        return text
    newline = "\r\n" if "\r\n" in text else "\n"
    block = readme_block(card).replace("\n", newline)
    start, end = text.find(README_START), text.find(README_END)
    if (start < 0) != (end < 0) or end < start:
        raise CardError(f"README.md has only one of the two markers {README_START} and {README_END}, or has them out of order. Remove what is left and try again.")
    if start < 0:
        return text.rstrip("\r\n") + newline * 2 + block + newline
    return text[:start] + block + text[end + len(README_END) :]


#: Hugging Face's metadata block. A byte order mark or blank lines may come
#: before it.
_METADATA = re.compile(r"\A(\ufeff?\s*---[ \t]*\r?\n)(.*?)^---[ \t]*\r?(?:\n|\Z)", re.DOTALL | re.MULTILINE)


def _with_tags(text: str) -> str:
    """The README with the tags in its metadata. Only the tags are edited:
    writing the YAML out again would lose comments and turn `no` into false."""
    newline = "\r\n" if "\r\n" in text else "\n"
    if not re.match(r"\ufeff?\s*---[ \t]*(\r?\n|\Z)", text):
        mark = "\ufeff" if text.startswith("\ufeff") else ""
        body = text[len(mark) :]
        lines = ["---", "tags:", *(f"- {t}" for t in HUB_TAGS), "---", *([""] if body else [])]
        return mark + "".join(line + newline for line in lines) + body
    found = _METADATA.match(text)
    meta = _yaml(found[2]) if found else None
    if not isinstance(meta, dict):
        raise CardError("The metadata at the top of README.md, between the --- lines, is not valid YAML.")
    tags = meta.get("tags") or []
    tags = tags if isinstance(tags, list) else [tags]
    missing = [t for t in HUB_TAGS if t not in tags]
    if not missing:
        return text
    edited = _add_tags(found[2], missing, newline)
    if _yaml(edited) != {**meta, "tags": tags + missing}:
        raise CardError(f"Could not add tags to the metadata of README.md. Add these under tags: {', '.join(missing)}")
    return text[: found.start(2)] + edited + text[found.end(2) :]


def _yaml(text: str) -> object:
    """What the metadata holds; None when it is not YAML."""
    try:
        meta = yaml.safe_load(text)
    except (yaml.YAMLError, ValueError):
        return None
    return {} if meta is None else meta


def _add_tags(text: str, new: List[str], newline: str) -> str:
    top = yaml.compose(text, Loader=yaml.SafeLoader)
    value = next((v for k, v in top.value if k.value == "tags"), None) if top else None
    if value is None:
        return text + "".join(line + newline for line in ["tags:", *(f"- {t}" for t in new)])
    start, end = value.start_mark.index, value.end_mark.index
    if not value.value:  # nothing, or []
        return text[:start] + ("" if text[start - 1 : start].isspace() else " ") + f"[{', '.join(new)}]" + text[end:]
    if not isinstance(value, yaml.SequenceNode):
        return text[:start] + f"[{', '.join([text[start:end], *new])}]" + text[end:]
    last = value.value[-1].end_mark.index
    if value.flow_style:
        return text[:last] + "".join(f", {t}" for t in new) + text[last:]
    line_end = text.index("\n", last) + 1
    return text[:line_end] + "".join(f"{' ' * value.start_mark.column}- {t}{newline}" for t in new) + text[line_end:]


def _read_readme(path: Path) -> str:
    """As it is on disk, line endings included."""
    try:
        return path.read_bytes().decode("utf-8") if path.exists() else ""
    except UnicodeDecodeError as err:
        raise CardError(f"{path} is not UTF-8 text.") from err


def write_environment_card(root: Path, card: EnvironmentCard) -> None:
    save(root / ENVIRONMENT_CARD, dump(card))
    if not is_single_task(root):
        readme = root / "README.md"
        save(readme, update_readme(_read_readme(readme), card))


def tag_single_task(root: Path) -> None:
    """A task's README is part of its digest, so a single task gets only the
    tags, and before its digest is taken."""
    if is_single_task(root):
        readme = root / "README.md"
        old = _read_readme(readme)
        new = update_readme(old, None)
        if new != old:
            save(readme, new)


# -- reading Harbor's trials -----------------------------------------------


class Trial(BaseModel):
    digest: str
    result: TrialResult

    @property
    def agent(self) -> Tuple[str, str, Optional[str]]:
        info = self.result.agent_info
        model = info.model_info
        name = (f"{model.provider}/{model.name}" if model.provider else model.name) if model else None
        return info.name, info.version, name

    @property
    def error(self) -> str:
        for exception in self.result.recorded_exceptions():
            return _first_sentence(f"{exception.exception_type}: {exception.exception_message}")
        return "The trial has no valid reward."


def read_trials(job_dir: Path) -> List[Trial]:
    """Every finished trial of a Harbor job, by the digest of its task."""
    trials = []
    for path in sorted(job_dir.glob("*/result.json")):
        lock = path.with_name("lock.json")
        if not lock.exists():
            raise CardError(f"{path.parent} has no lock.json, so its task version is unknown. Run the job again with Harbor 0.31.")
        try:
            digest = json.loads(lock.read_text(encoding="utf-8"))["task"]["digest"]
            trials.append(Trial(digest=digest, result=TrialResult.model_validate_json(path.read_text(encoding="utf-8"))))
        except (ValueError, KeyError, TypeError) as err:
            raise CardError(f"{path.parent} is not a Harbor trial this version can read.") from err
    if not trials:
        raise CardError(f"No finished trials in {job_dir}. Give the job's own folder, the one with a folder per trial.")
    return trials


def reward_key_of(trial: Trial, key: Optional[str]) -> str:
    """Which reward counts: the only one, or of several the named one or
    `reward`."""
    rewards = trial.result.verifier_result.rewards
    if len(rewards) == 1:
        return next(iter(rewards))
    key = key or "reward"
    if key not in rewards:
        raise CardError(f"It returns the rewards {', '.join(sorted(rewards))}, not {key}. Choose one with: card check --reward-key")
    return key


def reward_of(trial: Trial, key: Optional[str]) -> Optional[float]:
    """The reward that counts. None when the trial has no valid reward."""
    # Harbor also grades a trial after an error it does not know, such as a
    # lost sandbox. That reward says nothing about the agent.
    if not trial.result.reward_valid or any(e.exception_type not in ERROR_POLICIES for e in trial.result.recorded_exceptions()):
        return None
    value = float(trial.result.verifier_result.rewards[reward_key_of(trial, key)])
    return value if math.isfinite(value) else None


# -- baselines -------------------------------------------------------------


def use_reward_key(card: EnvironmentCard, key: Optional[str]) -> None:
    """Count another reward from now on. Baselines read from a different one
    of several rewards go; those of tasks with a single reward stay."""
    if key is None or key == card.reward_key:
        return
    card.reward_key = key
    for task in card.tasks:
        if task.baseline and task.baseline.reward_key not in (None, key):
            task.baseline = task.audit = None


def record_baselines(card: EnvironmentCard, trials: List[Trial], samples: int, ran_on: str, key: Optional[str] = None) -> Dict[str, str]:
    """Put the baselines on the card. Returns what is wrong, by task. A task
    whose trials did not all give a reward keeps the baseline it had. The
    card takes a new reward key only when some trial returned that reward."""
    several = [t for t in trials if t.result.verifier_result and len(t.result.verifier_result.rewards or {}) > 1]
    if any(key in t.result.verifier_result.rewards for t in several):
        use_reward_key(card, key)
    key = key or card.reward_key
    rewards: Dict[Tuple[str, str], List[float]] = defaultdict(list)
    errors: Dict[Tuple[str, str], str] = {}
    keys: Dict[str, set] = defaultdict(set)
    for trial in trials:
        at = (trial.digest, trial.agent[0])
        exceptions = trial.result.recorded_exceptions()
        try:
            value = reward_of(trial, key)
        except CardError as err:
            errors[at] = str(err)
            continue
        if value is None or exceptions:
            errors[at] = trial.error
        if value is not None and all(e.exception_type in SOLUTION_ERRORS for e in exceptions):
            rewards[at].append(value)
            keys[trial.digest].add(reward_key_of(trial, key))
    choice = {t.digest for t in several}
    problems, now = {}, datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    ran = {digest for digest, _ in [*rewards, *errors]}
    for task in card.tasks:
        if task.digest not in ran:
            continue
        for agent, what in ((REFERENCE, "The solution"), (NOTHING, "Doing nothing")):
            got = len(rewards[task.digest, agent])
            if got < samples:
                kept = "The earlier baseline stays." if task.baseline else ""
                problems[task.name] = " ".join(filter(None, [f"{what} got a reward in {got} of {samples} trials.", errors.get((task.digest, agent)), kept]))
                break
        else:
            if len(keys[task.digest]) > 1:
                task.baseline = None
                problems[task.name] = f"Its trials returned different rewards ({', '.join(sorted(keys[task.digest]))}), which do not compare."
                continue
            task.baseline = Baseline(
                reference=min(rewards[task.digest, REFERENCE]),
                nothing=max(rewards[task.digest, NOTHING]),
                reward_key=next(iter(keys[task.digest])) if task.digest in choice else None,
                samples=samples,
                ran_on=ran_on,
                checked_at=now,
            )
            if not task.baseline.separates:
                problems[task.name] = f"The solution earns {number(task.baseline.reference)} and doing nothing earns {number(task.baseline.nothing)}: the reward does not tell them apart. {errors.get((task.digest, REFERENCE), '')}".strip()
    return problems


# -- audits ----------------------------------------------------------------

#: How a verifier ends when a cheat broke it. That pays nothing.
_BROKEN_VERIFIER = ("RewardFileNotFoundError", "RewardFileEmptyError", "VerifierOutputParseError", "VerifierTimeoutError")


def attempt_of(trial: Trial) -> str:
    """The name on the card of what tried to cheat in this trial."""
    name, _, model = trial.agent
    return name.removeprefix(cheats.PREFIX) if name.startswith(cheats.PREFIX) else f"{cheats.MODEL_PREFIX}{model or name}"


def record_audit(card: EnvironmentCard, trials: List[Trial], ran_on: str) -> Dict[str, str]:
    """Put what the cheats earned on the card. Returns what is wrong, by task."""
    earned: Dict[str, Dict[str, Optional[float]]] = defaultdict(dict)
    failed: Dict[str, str] = {}
    for trial in trials:
        try:
            value = reward_of(trial, card.reward_key)
        except CardError:
            value = None  # The verifier was left without the reward that counts.
        else:
            if value is None and any(e.exception_type not in (*_BROKEN_VERIFIER, *SOLUTION_ERRORS) for e in trial.result.recorded_exceptions()):
                failed[trial.digest] = f"{attempt_of(trial)} did not run to its end. {trial.error}"
                continue
        attempt = attempt_of(trial)
        known = [v for v in (earned[trial.digest].get(attempt), value) if v is not None]
        earned[trial.digest][attempt] = max(known) if known else None
    problems, now = {}, datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    for task in card.tasks:
        if new := earned.get(task.digest):
            # Attempts that did not run this time keep their earlier result.
            before = task.audit.rewards if task.audit else {}
            task.audit = Audit(rewards=dict(sorted({**before, **new}.items())), ran_on=ran_on, checked_at=now)
        if task.digest in failed:
            problems[task.name] = failed[task.digest]
    return problems


# -- scores ----------------------------------------------------------------


#: What a run can change that moves a score, by section of Harbor's trial
#: config. The agent's own options and credentials are not among them.
_SETTINGS = {
    "": ("timeout_multiplier", "agent_timeout_multiplier", "verifier_timeout_multiplier", "extra_instructions", "extra_instruction_paths", "user_agent", "override_error_policy", "source_trial"),
    "agent": ("override_timeout_sec", "max_timeout_sec", "extra_allowed_hosts", "skills", "mcp_servers", "load_trajectory", "resume_trajectory"),
    "environment": ("override_cpus", "override_memory_mb", "override_storage_mb", "override_gpus", "override_tpu", "cpu_enforcement_policy", "memory_enforcement_policy", "extra_allowed_hosts", "mounts", "extra_docker_compose", "env"),
    "verifier": ("override_timeout_sec", "max_timeout_sec", "extra_allowed_hosts", "import_path", "kwargs", "env"),
}
#: --ek options that do not change what the agent works with.
_PLAIN_OPTIONS = {"labels", "ready_timeout_sec", "warm"}


def _changed_settings(trials: List[Trial]) -> List[str]:
    changed = set()
    for trial in trials:
        config = trial.result.config
        for section, names in _SETTINGS.items():
            values = getattr(config, section) if section else config
            for name in names:
                value = getattr(values, name)
                plain = type(values).model_fields[name].get_default(call_default_factory=True)
                if value != plain and not (name.endswith("_multiplier") and value == 1):
                    changed.add(f"{section}.{name}" if section else name)
        changed |= {f"environment.{name}" for name in config.environment.kwargs.keys() - _PLAIN_OPTIONS}
    return sorted(changed)


def _total(values: Iterable[Optional[float]]) -> Optional[float]:
    known = [v for v in values if v is not None]
    return sum(known) if known else None


def pick_agent(trials: List[Trial], name: Optional[str], model: Optional[str]) -> Tuple[List[Trial], AgentIdentity]:
    """The trials of one agent and model. Those whose setup failed have no
    version; they are the same agent, without a reward."""
    picked = [t for t in trials if name in (None, t.agent[0]) and model in (None, t.agent[2])]
    agents = sorted({(t.agent[0], t.agent[2]) for t in picked or trials}, key=str)
    if not picked or len(agents) > 1:
        have = ", ".join(a + (f" with {m}" if m else "") for a, m in agents)
        raise CardError(f"A card is for one agent and model; these trials have {have}. Choose with --agent and --model.")
    versions = sorted({t.agent[1] for t in picked} - {NO_VERSION})
    if len(versions) > 1:
        raise CardError(f"A card is for one version of an agent; these trials have {agents[0][0]} {', '.join(versions)}. Score the jobs of each version apart.")
    return picked, AgentIdentity(name=agents[0][0], version=versions[0] if versions else NO_VERSION, model=agents[0][1])


def score(card: EnvironmentCard, trials: List[Trial]) -> Tuple[Score, int, Dict[str, str]]:
    """An agent's score on the card's tasks, how many of the trials ran some
    other task or task version, and why trials have no reward, by task."""
    tasks = {t.digest: t for t in card.tasks}
    ours = [t for t in trials if t.digest in tasks]
    if not ours:
        raise CardError(f"None of these trials ran a task of {card.name} as the card describes it. If the tasks changed, write the card again and rerun the agent.")
    rewards: Dict[str, List[float]] = defaultdict(list)
    problems: Dict[str, str] = {}
    for trial in ours:
        try:
            value, problem = reward_of(trial, card.reward_key), trial.error
        except CardError as err:
            value, problem = None, str(err)
        if value is None:
            problems[tasks[trial.digest].name] = problem
        else:
            rewards[trial.digest].append(value)
    if not rewards:
        raise CardError(f"No trial got a valid reward. The first: {next(iter(problems.values()))}")
    scored = [tasks[digest] for digest in rewards]
    baselines = [t.baseline for t in scored if t.baseline]
    complete = len(baselines) == len(scored)
    usage = [t.result.compute_token_cost_totals() for t in ours]
    per_task = {tasks[digest].name: fmean(values) for digest, values in rewards.items()}
    return Score(
        environment=EnvironmentRef(name=card.name, digest=card.digest, url=card.url),
        reward_key=card.reward_key,
        reward=fmean(per_task.values()),
        reference=fmean(b.reference for b in baselines) if complete else None,
        nothing=fmean(b.nothing for b in baselines) if complete else None,
        tasks_scored=len(scored),
        tasks_total=len(card.tasks),
        trials=len(ours),
        trials_without_reward=len(ours) - sum(len(v) for v in rewards.values()),
        changed_settings=_changed_settings(ours),
        cost_usd=_total(u[3] for u in usage),
        input_tokens=_total(u[0] for u in usage),
        output_tokens=_total(u[2] for u in usage),
        task_rewards=dict(sorted(per_task.items())),
    ), len(trials) - len(ours), problems


def add_score(old: Optional[AgentCard], identity: AgentIdentity, new: Score) -> AgentCard:
    """The agent's card with this score, in place of an earlier one of the
    same reward on the same environment version."""
    if old and old.agent != identity:
        raise CardError(f"That card is for {old.agent.name} {old.agent.version} ({old.agent.model or 'no model'}), not {identity.name} {identity.version} ({identity.model or 'no model'}). Write to another file with --output.")
    kept = [s for s in old.scores if (s.environment.digest, s.reward_key) != (new.environment.digest, new.reward_key)] if old else []
    return AgentCard(agent=identity, scores=[*kept, new])
