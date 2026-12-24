"""What a task's image was built with: the ENV and WORKDIR its Dockerfile ends
up with. A Gregale session does not apply them to the commands it runs.

This follows Docker's own rules for the instructions it needs (FROM, ARG, ENV
and WORKDIR): a stage goes on from the earlier stage it is built from, heredoc
bodies are not instructions, and a value may use ${NAME:-word} and ${NAME:+word}.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import Dict, Iterator, List, Optional, Set, Tuple

DEFAULT_PATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

_HEREDOC = re.compile(r"(?:^|\s)\d*<<(-?)([\"']?)([A-Za-z_][\w.-]*)\2(?=[\s;|&>)]|$)")
_ESCAPE = re.compile(r"#\s*escape\s*=\s*([\\`])\s*$", re.IGNORECASE)
_NAME = re.compile(r"[A-Za-z_]\w*")
_FROM = re.compile(r"(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?\s*$", re.IGNORECASE)


class Unreadable(ValueError):
    """A value this module cannot expand the way Docker does."""


@dataclass
class ImageConfig:
    """The final stage's settings."""

    env: Dict[str, str] = field(default_factory=dict)
    #: None when no stage of the image sets one.
    workdir: Optional[str] = None
    #: Why workdir is not known, though the Dockerfile sets one.
    workdir_problem: Optional[str] = None
    #: ENV names left out or built from a name the Dockerfile does not set.
    problems: List[str] = field(default_factory=list)


@dataclass
class _Stage:
    env: Dict[str, str] = field(default_factory=dict)
    args: Dict[str, str] = field(default_factory=dict)
    workdir: Optional[str] = None
    workdir_problem: Optional[str] = None
    problems: List[str] = field(default_factory=list)

    def child(self) -> "_Stage":
        return _Stage(dict(self.env), dict(self.args), self.workdir, self.workdir_problem, list(self.problems))

    def names(self) -> Dict[str, str]:
        # An ENV wins over an ARG of the same name.
        return {"PATH": DEFAULT_PATH, **self.args, **self.env}


def read(text: str) -> ImageConfig:
    """The settings of the last stage of the Dockerfile text."""
    escape, steps = _instructions(text)
    global_args: Dict[str, str] = {}
    named: Dict[str, _Stage] = {}
    stage: Optional[_Stage] = None
    for name, value in steps:
        if name == "FROM":
            match = _FROM.match(value)
            image, alias = match.groups() if match else (value, None)
            try:
                image, _ = _expand(image, global_args, escape)
            except Unreadable:
                pass  # not the name of an earlier stage
            base = named.get(image.lower())
            stage = base.child() if base else _Stage()
            if alias:
                named[alias.lower()] = stage
        elif name == "ARG":
            _arg(value, global_args, stage, escape)
        elif stage is not None and name == "ENV":
            _env(value, stage, escape)
        elif stage is not None and name == "WORKDIR":
            _workdir(value, stage, escape)
    if stage is None:
        return ImageConfig()
    return ImageConfig(stage.env, stage.workdir, stage.workdir_problem, stage.problems)


def _instructions(text: str) -> Tuple[str, List[Tuple[str, str]]]:
    """The escape character, and each instruction with its value on one line."""
    lines = text.lstrip("\ufeff").splitlines()
    escape = "\\"
    for line in lines:
        if not re.match(r"\s*#\s*\w+\s*=", line):
            break  # directives come first
        if match := _ESCAPE.match(line.strip()):
            escape = match.group(1)
    steps: List[Tuple[str, str]] = []
    at = 0
    while at < len(lines):
        joined, more = "", True
        while more and at < len(lines):
            line = lines[at]
            at += 1
            if not line.strip() or line.lstrip().startswith("#"):
                more = bool(joined)  # skipped, inside an instruction too
                continue
            body = line.rstrip()
            more = body.endswith(escape)
            joined += body[:-1] if more else line
        parts = joined.split(None, 1)
        if not parts:
            continue
        name, value = parts[0].upper(), parts[1].strip() if len(parts) > 1 else ""
        steps.append((name, value))
        if name in ("RUN", "COPY", "ADD"):
            at = _after_heredocs(value, lines, at)
    return escape, steps


def _after_heredocs(value: str, lines: List[str], at: int) -> int:
    """The line after the bodies of the heredocs that value opens."""
    for dash, _, word in _HEREDOC.findall(value):
        for end in range(at, len(lines)):
            if (lines[end].lstrip("\t") if dash else lines[end]) == word:
                at = end + 1
                break
    return at


def _arg(value: str, global_args: Dict[str, str], stage: Optional[_Stage], escape: str) -> None:
    args = global_args if stage is None else stage.args
    for word in _words(value, escape):
        name, given, default = word.partition("=")
        try:
            if given:
                args[name], _ = _expand(default, global_args if stage is None else stage.names(), escape)
            elif stage is not None and name in global_args:
                args[name] = global_args[name]
        except Unreadable:
            args.pop(name, None)


def _env(value: str, stage: _Stage, escape: str) -> None:
    words = list(_words(value, escape))
    if words and "=" not in words[0]:  # ENV name the rest of the line
        pairs = [(words[0], value[len(words[0]) :].strip())]
    else:
        pairs = [(name, val) for name, _, val in (word.partition("=") for word in words)]
    before = stage.names()  # an instruction does not see its own values
    for name, raw in pairs:
        try:
            stage.env[name], unset = _expand(raw, before, escape)
            if unset:
                stage.problems.append(f"{name} uses {', '.join(sorted(unset))}, which the Dockerfile does not set; it was taken as empty")
        except Unreadable as err:
            stage.env.pop(name, None)
            stage.problems.append(f"{name} was left out: {err}")


def _workdir(value: str, stage: _Stage, escape: str) -> None:
    try:
        path, unset = _expand(value, stage.names(), escape)
        if unset:
            raise Unreadable(f"{', '.join(sorted(unset))} is not set in the Dockerfile")
    except Unreadable as err:
        stage.workdir, stage.workdir_problem = None, f"WORKDIR {value}: {err}"
        return
    if path.startswith("/"):
        stage.workdir, stage.workdir_problem = path, None
    elif path and not stage.workdir_problem:
        stage.workdir = f"{(stage.workdir or '').rstrip('/')}/{path}"


def _words(value: str, escape: str) -> Iterator[str]:
    """value cut at blanks outside quotes, with its quotes and escapes kept."""
    word, quote, at = "", "", 0
    while at < len(value):
        char = value[at]
        if char == escape and quote != "'" and at + 1 < len(value):
            word += value[at : at + 2]
            at += 2
            continue
        if quote:
            quote = "" if char == quote else quote
        elif char in "\"'":
            quote = char
        elif char.isspace():
            if word:
                yield word
            word = ""
            at += 1
            continue
        word += char
        at += 1
    if word:
        yield word


def _expand(value: str, names: Dict[str, str], escape: str) -> Tuple[str, Set[str]]:
    """value without its quotes and with its variables put in, and the names
    it uses that are not set (Docker takes those as empty)."""
    out, quote, at = "", "", 0
    unset: Set[str] = set()
    while at < len(value):
        char = value[at]
        if char == escape and quote != "'" and at + 1 < len(value):
            following = value[at + 1]
            # In double quotes only these are escaped; others keep the escape.
            out += following if not quote or following in f'"${escape}' else char + following
            at += 2
        elif char == quote:
            quote, at = "", at + 1
        elif not quote and char in "\"'":
            quote, at = char, at + 1
        elif char == "$" and quote != "'":
            text, at, missing = _variable(value, at + 1, names, escape)
            out += text
            unset |= missing
        else:
            out, at = out + char, at + 1
    return out, unset


def _variable(value: str, at: int, names: Dict[str, str], escape: str) -> Tuple[str, int, Set[str]]:
    """What the $ before at stands for, and where the text goes on."""
    braced = value[at : at + 1] == "{"
    match = _NAME.match(value, at + braced)
    if not match:
        if braced:
            raise Unreadable(f"cannot expand {value[at - 1:]}")
        return "$", at, set()
    name, at = match.group(), match.end()
    if not braced:
        return names.get(name, ""), at, set() if name in names else {name}
    end = _closing(value, at, escape)
    operator, end = value[at:end], end + 1
    if not operator:
        return names.get(name, ""), end, set() if name in names else {name}
    kind = re.match(r":?[-+]", operator)
    if not kind:
        raise Unreadable(f"${{{name}{operator}}} is a form this package does not expand")
    present = name in names and (bool(names[name]) or not kind.group().startswith(":"))
    if kind.group().endswith("-") and present:
        return names[name], end, set()
    if kind.group().endswith("+") and not present:
        return "", end, set()
    text, unset = _expand(operator[kind.end() :], names, escape)
    return text, end, unset


def _closing(value: str, at: int, escape: str) -> int:
    """Where the } is that ends the ${ value[at] is in."""
    depth = 1
    while at < len(value):
        if value[at] == escape:
            at += 1
        elif value.startswith("${", at):
            depth, at = depth + 1, at + 1
        elif value[at] == "}":
            depth -= 1
            if not depth:
                return at
        at += 1
    raise Unreadable("a ${ is not closed")
