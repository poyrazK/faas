"""Which ignore files a sync of a local directory reads, and Git's pattern
grammar where it differs from path.Match's: a port of pkg/wsync's
gitignore.go, which says why each rule is what it is."""

from __future__ import annotations

import os
import subprocess
from dataclasses import dataclass
from typing import List, Optional, Tuple


@dataclass
class LocalRepo:
    """The repository a directory is in: its top, the Git directory its
    worktrees share, and the segments from top to the directory."""

    top: str
    git_dir: str
    inside: List[str]


def find_repo(d: str) -> Optional[LocalRepo]:
    """Walks up from d, as Git does, without needing Git."""
    inside: List[str] = []
    at = d
    while True:
        git_dir = _git_dir_of(at)
        if git_dir:
            return LocalRepo(at, git_dir, inside)
        up = os.path.dirname(at)
        if up == at:
            return None
        inside.insert(0, os.path.basename(at))
        at = up


def _text(path: str) -> Optional[str]:
    try:
        with open(path, encoding="utf-8", errors="surrogateescape") as f:
            return f.read().strip()
    except OSError:
        return None


def _git_dir_of(d: str) -> Optional[str]:
    git_dir = os.path.join(d, ".git")
    link = _text(git_dir)
    if link is not None:
        if not link.startswith("gitdir:"):
            return None
        git_dir = os.path.join(d, link[len("gitdir:") :].strip())
    if not os.path.exists(os.path.join(git_dir, "HEAD")):
        return None
    common = _text(os.path.join(git_dir, "commondir"))
    return git_dir if common is None else os.path.join(git_dir, common)


def git_config(d: str, kind: str, key: str) -> Optional[str]:
    """One Git setting, or None when it is not set."""
    try:
        out = subprocess.run(
            ["git", "config", f"--type={kind}", "--get", key], cwd=d, stdin=subprocess.DEVNULL, capture_output=True, timeout=10, check=True
        ).stdout
    except (OSError, subprocess.SubprocessError):
        return None
    text = os.fsdecode(out)
    return text[:-1] if text.endswith("\n") else text


def git_excludes_file(d: str, top: str) -> Optional[str]:
    """The user's own ignore file. A setting that is empty names none, as in Git."""
    file = git_config(d, "path", "core.excludesFile")
    if file is not None:
        return os.path.join(top, file) if file else None
    config = os.environ.get("XDG_CONFIG_HOME") or os.path.join(os.path.expanduser("~"), ".config")
    return os.path.join(config, "git", "ignore")


def trim_pattern(line: str) -> str:
    """Drops the blanks a line ends with; a last space written "\\ " becomes "[ ]"."""
    cut = line.rstrip(" \t")
    escapes = len(cut) - len(cut.rstrip("\\"))
    if escapes % 2 == 0 or len(cut) == len(line) or line[len(cut)] != " ":
        return cut
    return cut[:-1] + "[ ]"


def canonical_segment(s: str) -> str:
    """A pattern's segment, which may use Git's grammar, in path.Match's."""
    out = ""
    i = 0
    while i < len(s):
        if s[i] == "\\":
            out += s[i : i + 2]
            i += 2
        elif s[i] == "[":
            end = _class_end(s, i)
            if end < 0:
                return s  # not a pattern: the caller refuses it
            out += _canonical_class(s[i + 1 : end])
            i = end + 1
        else:
            out += s[i]
            i += 1
    return out


def _class_end(s: str, i: int) -> int:
    i += 1
    if s[i : i + 1] in ("!", "^"):
        i += 1
    first = True
    while i < len(s):
        if s[i] == "\\":
            i += 1
        elif s[i] == "]" and not first:
            return i
        first = False
        i += 1
    return -1


def _canonical_class(inner: str) -> str:
    out = "["
    if inner[0] in "!^":
        out, inner = "[^", inner[1:]
    i = 0
    while i < len(inner):
        c = inner[i]
        if c == "\\" and i + 1 < len(inner):
            out += inner[i : i + 2]
            i += 1
        elif c == "]" or (c == "-" and i in (0, len(inner) - 1)):
            out += "\\" + c
        else:
            out += c
        i += 1
    return out + "]"


def fold_segment(s: str) -> str:
    """Makes a canonical segment match its ASCII letters in either case."""
    out = ""
    in_class = False
    i = 0
    while i < len(s):
        if in_class:
            lo, after = _pattern_char(s, i)
            hi = lo
            if s[after : after + 1] == "-":
                hi, after = _pattern_char(s, after + 1)
            out += s[i:after]
            a, b = _other_case(lo), _other_case(hi)
            if a and b and (lo < "a") == (hi < "a"):
                out += a if hi == lo else f"{a}-{b}"
            i = after
            if s[i : i + 1] == "]":
                out += "]"
                in_class = False
                i += 1
        elif s[i] == "[":
            in_class = True
            out += "["
            i += 1
            if s[i : i + 1] == "^":
                out += "^"
                i += 1
        else:
            c, after = _pattern_char(s, i)
            other = _other_case(c)
            out += f"[{c}{other}]" if other else s[i:after]
            i = after
    return out


def _pattern_char(s: str, i: int) -> Tuple[str, int]:
    if s[i : i + 1] == "\\" and i + 1 < len(s):
        return s[i + 1], i + 2
    return s[i : i + 1], i + 1


def _other_case(c: str) -> str:
    return c.swapcase() if len(c) == 1 and c.isascii() and c.isalpha() else ""
