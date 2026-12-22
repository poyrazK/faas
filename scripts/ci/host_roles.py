#!/usr/bin/env python3
"""Per-role content hashes of the host roles a bootstrap play runs
(docs/adr/20261018133100-host-configuration-lane.md).

A role's content is everything the repository decides about what Ansible
does when it runs the role on a host:

  * the role's own files under deploy/ansible/roles/<role>/ (tasks,
    handlers, defaults, vars, meta, templates, files), except
    documentation (*.md) and tests;
  * every repository path the role's task, handler, variable and meta
    files name outside the role: relative `src:` and `include_tasks:`
    paths (`../../_shared/templates/x.j2`), and `{{ role_path }}/...` and
    `{{ playbook_dir }}/...` paths, resolved as Ansible resolves them. A
    directory counts as every file under it;
  * the content of every role it includes (include_role, import_role,
    meta dependencies);
  * its entries in the group's plays (the `- role:` item with its `when:`,
    `tags:` and vars), without comments.

What every role of a group shares are the group's globals: the bodies of
the bootstrap.yml plays that target the group, without their roles:
lists; ansible.cfg; requirements.yml (collection pins). A globals change
changes every role.

group_vars and host_vars are hashed per variable (ADR-20261117140000): a
role's content includes the definition of every top-level variable its
files or its play entry name, and of every variable those definitions name
in turn. A variable the plays' bodies name is a global. A role that reads
variables by computed name (vars[...], lookup('vars'), hostvars, varnames)
depends on every variable, and a vars file that is not a plain top-level
mapping is a global file. A switch only the converge playbooks read
(node_join.yml) is no role's content, so changing it converges nothing. The rendered inventory and
the operator variables are not in the repository: `gregalectl deploy
converge-control-plane` hashes those (ADR-580). The converge playbooks
themselves (control_plane_converge.yml, node_join.yml) are the lanes'
machinery, not role content, and neither is the role selection condition
(SELECTION) every role entry carries.

A hash is sha256 over a preamble, the role name, its entries and every
input's path and bytes in path order. It depends on content only, so two
commits with the same role content give the same hash.

Usage:
  host_roles.py hashes  [--group G] [--commit REV | --root DIR]
  host_roles.py changed [--group G] --to REV (--from REV | --record FILE)
  host_roles.py owners  [--group G] [--commit REV | --root DIR]
  host_roles.py check   [--root DIR]     every role reference resolves
"""
import argparse
import hashlib
import json
import os
import posixpath
import re
import subprocess
import sys
import weakref

# 2: group_vars and host_vars hashed per variable (ADR-20261117140000).
FORMAT = 2
ANSIBLE = "deploy/ansible"
ROLES = ANSIBLE + "/roles"
BOOTSTRAP = ANSIBLE + "/bootstrap.yml"
GROUPS = ("control_plane", "compute_nodes")
# The role selection condition a play's role entries carry: lets a
# converge run apply only the roles whose content changed. It is not role
# content, so it is dropped before hashing.
SELECTION = re.compile(r"faas_(?:cp|join)_converge_roles")
COMMON_FILES = (ANSIBLE + "/ansible.cfg", ANSIBLE + "/requirements.yml")
# Role subdirectories whose YAML Ansible executes or loads; files/ and
# templates/ are data a task names, scanned for nothing.
SCANNED_DIRS = ("tasks", "handlers", "defaults", "vars", "meta")
# Where Ansible looks up a relative path a role names.
LOOKUP_DIRS = ("files", "templates", "tasks", "handlers", "vars", "defaults")
NOT_CONTENT = re.compile(r"(^|/)(tests|molecule)/|\.md$")
REFERENCES = (
    ("role", re.compile(r"\{\{\s*role_path\s*\}\}/([^\s\"'{}]*)")),
    ("playbook", re.compile(r"\{\{\s*playbook_dir\s*\}\}/([^\s\"'{}]*)")),
    ("relative", re.compile(r"(?<![\w/.{}-])((?:\.\./)+[^\s\"'{}]*)")),
)
# A Jinja/YAML identifier: a variable a text may name.
IDENTIFIER = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")
# A top-level key of a vars file.
TOP_KEY = re.compile(r"^([A-Za-z_][A-Za-z0-9_]*)\s*:(?:\s|$)")
# Variable reads by computed name: such a role depends on every variable.
DYNAMIC_VARS = re.compile(r"\bvars\s*\[|\bvarnames\b|(?:lookup|query)\(\s*[\"']vars[\"']")
# hostvars indexes hosts; the variables it reads are then named by literal
# attribute, and those names are identifiers of the text like any other
# reference. These are the shapes that read only literal names
# (docs/adr/20261122170000-continuous-unit-lane.md, "Literal hostvars").
# Every other use of hostvars (a computed attribute, the whole host dict
# passed on, dumped or iterated) still reads every variable.
_LIT = r"[A-Za-z_][\w.]*"
_SUB = r"\[(?:[^\[\]]|\[[^\[\]]*\])*\]"  # one subscript, one level of nesting
# A dict method reads variables by computed name (or all of them).
_METHODS = ("get", "items", "keys", "values")
_ATTR = r"\.(?!(?:" + "|".join(_METHODS) + r")\b)[A-Za-z_]\w*(?!\s*\()"
# Filters over host dicts that name variables only literally...
_DICT_FILTER = (r"(?:(?:selectattr|rejectattr)\(\s*'" + _LIT + r"'[^()]*\)"
                r"|(?:select|reject|list|sort|unique)\b)")
# ...then one that turns them into values, so no host dict leaves the
# expression (a dict bound by `for`/`set` or passed on could be read by
# computed name later)...
_TO_VALUE = r"(?:map\(\s*attribute\s*=\s*'(?!value')" + _LIT + r"'\s*\)|length\b)"
# ...and any filters over those values.
_VALUE_FILTER = (r"(?:map\(\s*attribute\s*=\s*'" + _LIT + r"'\s*\)|map\(\s*'bool'\s*\)"
                 r"|(?:select|reject|list|length|sort|unique|first|last)\b)")
_CHAIN = (r"(?:\s*\|\s*" + _DICT_FILTER + r")*\s*\|\s*" + _TO_VALUE +
          r"(?:\s*\|\s*" + _VALUE_FILTER + r")*")
_END = r"(?!\s*\||\s*\[|\s*\.)"  # the chain is the whole expression's use of the host dicts
LITERAL_HOSTVARS = (
    # hostvars[h].name, hostvars[h]['name'] (not .get(...), .items() ...)
    re.compile(r"\bhostvars\s*" + _SUB + r"\s*(?:" + _ATTR + r"|\[\s*['\"][A-Za-z_]\w*['\"]\s*\])"),
    # map('extract', hostvars, 'name')
    re.compile(r"map\(\s*'extract'\s*,\s*hostvars\s*,\s*'[A-Za-z_]\w*'\s*\)"),
    # map('extract', hostvars) | selectattr('name', ...) | map(attribute='name') | list ...
    re.compile(r"map\(\s*'extract'\s*,\s*hostvars\s*\)" + _CHAIN + _END),
    # hostvars | dict2items | selectattr('value.name', ...) | map(attribute='key') | list ...
    re.compile(r"\bhostvars\s*\|\s*dict2items" + _CHAIN + _END),
    # tests for a host, not reads of a variable
    re.compile(r"\bhostvars\s+is\s+defined\b"),
    re.compile(r"\bin\s+hostvars\b"),
)
# {%- set hv = hostvars[h] ... -%}: literal when every later use of hv is hv.name.
SET_HOSTVARS = re.compile(r"\bset\s+([A-Za-z_]\w*)\s*=\s*hostvars\s*" + _SUB)


def literal_hostvars(text):
    """Whether every use of hostvars in text reads variables by literal
    name only (LITERAL_HOSTVARS, SET_HOSTVARS)."""
    if "hostvars" not in text:
        return True
    # A loop over hostvars itself binds whole host dicts (`in hostvars` is
    # otherwise a membership test).
    if re.search(r"\bfor\s+\w+(?:\s*,\s*\w+)*\s+in\s+hostvars\b", text):
        return False
    rest = text
    for alias in SET_HOSTVARS.findall(rest):
        # The set itself (alias =), then only attribute reads (hv.name, not
        # hv.get(k) or hv[k]).
        name = re.escape(alias)
        unbound = re.sub(r"\bset\s+" + name + r"\s*=", "set _ =", rest)
        attr = re.compile(r"\s*" + _ATTR)
        if any(not attr.match(unbound, m.end()) for m in re.finditer(r"\b" + name + r"\b", unbound)):
            return False
        rest = SET_HOSTVARS.sub("set _ = _", rest)
    for pattern in LITERAL_HOSTVARS:
        rest = pattern.sub("_", rest)
    return not re.search(r"\bhostvars\b", rest)


ROLE_INCLUDE = re.compile(r"(?:include_role|import_role):\s*\n?\s*name:\s*[\"']?([\w.-]+)")


def git(*args, root="."):
    out = subprocess.run(["git", *args], capture_output=True, cwd=root)
    if out.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)}: {out.stderr.decode(errors='replace').strip()}")
    return out.stdout


class Tree:
    """Repository files, read lazily: a commit (git_tree), a directory
    (fs_tree) or a dict of path -> bytes (tests)."""

    def __init__(self, paths, reader, label):
        self.paths = frozenset(paths)
        self.dirs = frozenset(_parents(self.paths))
        self._reader = reader
        self._cache = {}
        self.label = label

    def is_file(self, path):
        return path in self.paths

    def is_dir(self, path):
        return path in self.dirs

    def walk(self, prefix):
        prefix = prefix.rstrip("/") + "/"
        return sorted(p for p in self.paths if p.startswith(prefix))

    def read(self, path):
        if path not in self._cache:
            self._cache[path] = self._reader(path)
        return self._cache[path]

    def text(self, path):
        return self.read(path).decode("utf-8", errors="replace")


def _parents(paths):
    out = set()
    for p in paths:
        d = posixpath.dirname(p)
        while d and d not in out:
            out.add(d)
            d = posixpath.dirname(d)
    return out


def dict_tree(files, label="dict"):
    data = {p: (b if isinstance(b, bytes) else b.encode()) for p, b in files.items()}
    return Tree(data, data.__getitem__, label)


def git_tree(rev, root="."):
    """The tree of a commit, blobs read on demand through one cat-file."""
    sha = git("rev-parse", "--verify", f"{rev}^{{commit}}", root=root).decode().strip()
    blobs = {}
    for entry in git("ls-tree", "-r", "-z", "--full-tree", sha, root=root).split(b"\0"):
        if not entry:
            continue
        meta, path = entry.split(b"\t", 1)
        mode, kind, blob = meta.split()
        if kind == b"blob":
            blobs[path.decode()] = blob.decode()
    proc = []

    def read(path):
        if not proc:
            proc.append(subprocess.Popen(["git", "cat-file", "--batch"], cwd=root,
                                         stdin=subprocess.PIPE, stdout=subprocess.PIPE))
        p = proc[0]
        p.stdin.write(blobs[path].encode() + b"\n")
        p.stdin.flush()
        header = p.stdout.readline().split()
        size = int(header[2])
        body = p.stdout.read(size)
        p.stdout.read(1)
        return body

    def close():
        for p in proc:
            p.stdin.close()
            p.wait()
            p.stdout.close()

    tree = Tree(blobs, read, sha)
    weakref.finalize(tree, close)
    return tree


def fs_tree(root="."):
    """The checked-out files git tracks under root."""
    paths = [p for p in git("ls-files", "-z", root=root).decode().split("\0") if p]
    paths = [p for p in paths if os.path.isfile(os.path.join(root, p))]

    def read(path):
        with open(os.path.join(root, path), "rb") as fh:
            return fh.read()

    return Tree(paths, read, os.path.abspath(root))


def uncomment(text):
    """YAML text without comment-only lines and trailing blanks."""
    return "\n".join(line.rstrip() for line in text.split("\n")
                     if line.strip() and not line.lstrip().startswith("#"))


def plays(text):
    """Top-level plays of a playbook, as text."""
    return [c for c in re.split(r"(?m)^(?=- )", text) if c.startswith("- ")]


def play_hosts(play):
    m = re.search(r"(?m)^(?:- |  )hosts:\s*[\"']?([^\"'\n#]+)", play)
    return m.group(1).strip() if m else ""


def split_roles(play):
    """(play text without its roles: list, [(role, entry text)])."""
    m = re.search(r"(?m)^  roles:[ \t]*\n", play)
    if not m:
        return play, []
    end = re.search(r"(?m)^(?:  \S|\S)", play[m.end():])
    stop = m.end() + end.start() if end else len(play)
    section = play[m.end():stop]
    entries = []
    for chunk in re.split(r"(?m)^(?=    - )", section):
        if not chunk.startswith("    - "):
            continue
        body = entry_content(uncomment(chunk))
        name = re.match(r"\s*-\s*(?:role:\s*)?[\"']?([\w.-]+)", body)
        if name:
            entries.append((name.group(1), body))
    return play[:m.start()] + play[stop:], entries


def entry_content(entry):
    """A role entry without the selection condition, its when: in one
    form: `when: a` and `when: [a, SELECTION]` as a list are the same
    entry."""
    out, lines, i = [], entry.split("\n"), 0
    while i < len(lines):
        line = lines[i]
        m = re.match(r"^(\s*)when:\s*(.*)$", line)
        if not m:
            out.append(line)
            i += 1
            continue
        conditions = [m.group(2).strip()] if m.group(2).strip() else []
        listed = not conditions
        i += 1
        while listed and i < len(lines) and re.match(r"^\s+-\s+", lines[i]) \
                and len(lines[i]) - len(lines[i].lstrip()) > len(m.group(1)):
            conditions.append(re.sub(r"^\s+-\s+", "", lines[i]).strip())
            i += 1
        if len(conditions) == 1 and conditions[0].startswith("["):
            conditions = [c.strip() for c in conditions[0][1:-1].split(",")]
        conditions = [c for c in conditions if not SELECTION.search(c)]
        if conditions:
            out.append(f"{m.group(1)}when: " + (conditions[0] if len(conditions) == 1 else "[" + ", ".join(conditions) + "]"))
    return "\n".join(out)


def group_plays(tree, group):
    """(globals play text, ordered roles, {role: entry text}) for the plays
    of bootstrap.yml whose hosts pattern names group."""
    rest, order, entries = [], [], {}
    for play in plays(tree.text(BOOTSTRAP)):
        if group not in play_hosts(play):
            continue
        body, roles = split_roles(play)
        rest.append(uncomment(body))
        for name, entry in roles:
            if name not in entries:
                order.append(name)
                entries[name] = entry
            else:
                entries[name] += "\n" + entry
    if not rest:
        raise ValueError(f"{BOOTSTRAP} has no play for {group} in {tree.label}")
    return "\n".join(rest), order, entries


def references(text):
    """(kind, path) of every path a role file names."""
    text = uncomment(text)
    for kind, pattern in REFERENCES:
        for m in pattern.finditer(text):
            ref = m.group(1).rstrip(".,;:)]")
            if ref and ref not in ("../", ".."):
                yield kind, ref


def resolve(tree, role, source, kind, ref):
    """Repository files a reference names, or None when nothing matches."""
    role_dir = f"{ROLES}/{role}"
    if kind == "role":
        candidates = [f"{role_dir}/{ref}"]
    elif kind == "playbook":
        candidates = [f"{ANSIBLE}/{ref}"]
    else:
        candidates = [f"{role_dir}/{d}/{ref}" for d in LOOKUP_DIRS] + [f"{posixpath.dirname(source)}/{ref}"]
    for candidate in candidates:
        path = posixpath.normpath(candidate)
        if path.startswith("../") or path == "..":
            continue
        if tree.is_file(path):
            return [path]
        if tree.is_dir(path):
            return tree.walk(path)
    return None


class Roles:
    """Inputs of every role of a tree, computed once."""

    def __init__(self, tree):
        self.tree = tree
        self._own = {}
        self.unresolved = {}

    def own(self, role):
        """(role files, external inputs, included roles) of one role."""
        if role in self._own:
            return self._own[role]
        role_dir = f"{ROLES}/{role}"
        files = [p for p in self.tree.walk(role_dir) if not NOT_CONTENT.search(p[len(role_dir) + 1:])]
        external, included, missing = set(), set(), []
        for path in files:
            sub = path[len(role_dir) + 1:].split("/", 1)[0]
            if sub not in SCANNED_DIRS or not path.endswith((".yml", ".yaml")):
                continue
            text = self.tree.text(path)
            for kind, ref in references(text):
                found = resolve(self.tree, role, path, kind, ref)
                if found is None:
                    missing.append(f"{path}: {ref}")
                else:
                    external.update(found)
            included.update(ROLE_INCLUDE.findall(uncomment(text)))
            if sub == "meta":
                deps = re.search(r"(?ms)^dependencies:\s*\n(.*?)(?=^\S|\Z)", uncomment(text) + "\n")
                if deps:
                    included.update(re.findall(r"(?m)^\s*-\s*(?:role:\s*)?[\"']?([\w.-]+)", deps.group(1)))
        if missing:
            self.unresolved[role] = missing
        included.discard(role)
        self._own[role] = (files, external, included)
        return self._own[role]

    def inputs(self, role):
        """Every repository file the role reads, included roles' too."""
        seen, stack, out = {role}, [role], set()
        while stack:
            files, external, included = self.own(stack.pop())
            out.update(files)
            out.update(external)
            for name in included:
                if name not in seen:
                    seen.add(name)
                    stack.append(name)
        return out


def var_files(tree, group):
    """The group's group_vars and host_vars files."""
    paths = []
    for d in (f"{ANSIBLE}/group_vars/{group}", f"{ANSIBLE}/group_vars/all", f"{ANSIBLE}/host_vars"):
        paths.extend(p for p in tree.walk(d) if not NOT_CONTENT.search(p))
    return sorted(set(paths))


def globals_inputs(tree, group):
    """Every file that can change every role of the group: the common
    files and the vars files (group_owners maps them to "*"; the hashes
    read the vars per variable)."""
    return sorted(set([p for p in COMMON_FILES if tree.is_file(p)] + var_files(tree, group)))


def split_variables(text):
    """{name: definition} of a vars file's top-level keys, comments
    dropped, or None when the file is not a plain top-level mapping."""
    out, current = {}, None
    for line in uncomment(text).split("\n"):
        if line in ("---", "...") or not line:
            continue
        m = TOP_KEY.match(line)
        if m:
            current = m.group(1)
            out.setdefault(current, []).append(line)
        elif current is not None and (line[0].isspace() or line.startswith("- ")):
            out[current].append(line)
        else:
            return None
    return {name: "\n".join(lines) for name, lines in out.items()}


def identifiers(text):
    return set(IDENTIFIER.findall(text))


class Variables:
    """The group's variables, each with its definitions and the variables
    they name."""

    def __init__(self, tree, group):
        self.defs, self.global_files = {}, []
        for path in var_files(tree, group):
            parsed = split_variables(tree.text(path))
            if parsed is None:
                self.global_files.append(path)
                continue
            for name, text in parsed.items():
                self.defs.setdefault(name, []).append((path, text))
        names = set(self.defs)
        self.deps = {n: identifiers("\n".join(t for _, t in d)) & names - {n} for n, d in self.defs.items()}

    def closure(self, text):
        """Every variable text names, directly or through definitions; all
        of them when text reads variables by computed name."""
        if DYNAMIC_VARS.search(text) or not literal_hostvars(text):
            return set(self.defs)
        seen = identifiers(text) & set(self.defs)
        stack = list(seen)
        while stack:
            for name in self.deps[stack.pop()] - seen:
                seen.add(name)
                stack.append(name)
        return seen

    def fields(self, names):
        return [(f"var:{n}", "\n".join(f"{p}\n{t}" for p, t in self.defs[n]).encode()) for n in sorted(names)]


def digest(tree, preamble, fields, paths):
    h = hashlib.sha256()
    for name, body in [("format", preamble.encode()), *fields] + [(p, tree.read(p)) for p in sorted(paths)]:
        h.update(name.encode() + b"\0" + body + b"\0")
    return "sha256:" + h.hexdigest()


def group_hashes(tree, group, roles=None):
    """{format_version, group, globals, order, roles: {role: hash}}."""
    rest, order, entries = group_plays(tree, group)
    roles = roles or Roles(tree)
    variables = Variables(tree, group)
    common = [p for p in COMMON_FILES if tree.is_file(p)] + variables.global_files
    out = {"format_version": FORMAT, "group": group, "order": order, "roles": {}}
    out["globals"] = digest(tree, f"gregale-host-globals/{FORMAT}", [("group", group.encode()),
                            ("plays", rest.encode())] + variables.fields(variables.closure(rest)), common)
    for role in order:
        inputs = roles.inputs(role)
        text = "\n".join([entries[role]] + [tree.text(p) for p in sorted(inputs)])
        out["roles"][role] = digest(tree, f"gregale-host-role/{FORMAT}", [("role", role.encode()),
                                    ("entry", entries[role].encode())] + variables.fields(variables.closure(text)),
                                    inputs)
    return out


def group_owners(tree, group, roles=None):
    """{path: sorted roles whose content it is}; globals map to every role
    ("*")."""
    _, order, _ = group_plays(tree, group)
    roles = roles or Roles(tree)
    owners = {BOOTSTRAP: {"*"}}
    for path in globals_inputs(tree, group):
        owners.setdefault(path, set()).add("*")
    for role in order:
        for path in roles.inputs(role):
            owners.setdefault(path, set()).add(role)
    return {p: sorted(v) for p, v in owners.items()}


def notify_targets(tree, order):
    """{role: other roles whose handlers it notifies}, from handler names
    and listen: topics. A role converged alone must not skip a handler
    another role defines, so selecting it selects them too."""
    owners = {}
    for role in order:
        for path in tree.walk(f"{ROLES}/{role}/handlers"):
            if path.endswith((".yml", ".yaml")):
                for topic in _topics(uncomment(tree.text(path)), handlers=True):
                    owners.setdefault(topic, set()).add(role)
    deps = {}
    for role in order:
        for path in tree.walk(f"{ROLES}/{role}/tasks"):
            if path.endswith((".yml", ".yaml")):
                for topic in _topics(uncomment(tree.text(path)), handlers=False):
                    # A topic the role handles itself needs no other role.
                    if role not in owners.get(topic, ()):
                        deps.setdefault(role, set()).update(owners.get(topic, ()))
    return {role: owned for role, owned in deps.items() if owned}


def facts_set(text):
    """Names of the facts the set_fact tasks of a task file set."""
    names, lines = set(), uncomment(text).split("\n")
    for i, line in enumerate(lines):
        m = re.match(r"^(\s*(?:- )?)(?:ansible\.builtin\.)?set_fact:\s*(.*)$", line)
        if not m:
            continue
        if m.group(2):  # {a: 1, b: 2} or a=1 b=2
            names.update(re.findall(r"(?:^|[{,\s])[\"']?([A-Za-z_]\w*)[\"']?\s*[:=]", m.group(2)))
            continue
        depth = None
        for nxt in lines[i + 1:]:
            indent = len(nxt) - len(nxt.lstrip())
            if depth is None:
                depth = max(indent, len(m.group(1)) + 1)
            if indent < depth:
                break
            key = re.match(r"^[\"']?([A-Za-z_]\w*)[\"']?:(?:\s|$)", nxt.lstrip())
            if indent == depth and key:
                names.add(key.group(1))
    return names - {"cacheable"}


def fact_providers(tree, group, roles=None):
    """{role: earlier roles that set a fact it reads}. A fact set_fact sets
    lives for the rest of the play, so a later role can read it; converged
    without the role that sets it, the reader fails or renders its default
    (docs/adr/20261115120000-full-release-converge-speed.md, Amendment 1).
    A role that sets the fact itself needs no other role. Registered results
    are not followed: a role reads another's only behind `is defined`."""
    _, order, entries = group_plays(tree, group)
    roles = roles or Roles(tree)
    variables = Variables(tree, group)
    providers, deps = {}, {}
    for role in order:
        texts = {p: uncomment(tree.text(p)) for p in roles.inputs(role)}
        own = set().union(*(facts_set(t) for p, t in texts.items() if p.endswith((".yml", ".yaml"))))
        text = "\n".join([entries[role], *texts.values()])
        read = identifiers(text)
        for name in variables.closure(text):
            read.update(*(identifiers(definition) for _, definition in variables.defs[name]))
        found = set().union(*(providers.get(name, ()) for name in read - own))
        if found:
            deps[role] = found
        for name in own:
            providers.setdefault(name, set()).add(role)
    return deps


def dependencies(tree, group, roles=None):
    """{role: roles a converge that selects it must select too}: the owners
    of the handlers it notifies (notify_targets) and the setters of the
    facts it reads (fact_providers)."""
    _, order, _ = group_plays(tree, group)
    deps = {role: set(owned) for role, owned in notify_targets(tree, order).items()}
    for role, found in fact_providers(tree, group, roles).items():
        deps.setdefault(role, set()).update(found)
    return deps


def _topics(text, handlers):
    keys = ("name", "listen") if handlers else ("notify",)
    lines = text.split("\n")
    for i, line in enumerate(lines):
        m = re.match(r"^(\s*)(?:- )?(\w+):\s*(.*)$", line)
        if not m or m.group(2) not in keys:
            continue
        if handlers and m.group(2) == "name" and not line.startswith("- name:"):
            continue
        value = m.group(3).strip()
        if value.startswith("["):
            yield from (v.strip().strip("\"'") for v in value.strip("[]").split(",") if v.strip())
        elif value:
            yield value.strip("\"'")
        else:
            indent = len(m.group(1))
            for nxt in lines[i + 1:]:
                item = re.match(r"^(\s*)-\s+(.+)$", nxt)
                if not item or len(item.group(1)) < indent:
                    break
                yield item.group(2).strip().strip("\"'")


RESTART_STATE = re.compile(r"\bstate:\s*['\"]?(?:restarted|stopped)\b")


def _restarts(chunk, service):
    """Whether one task or handler restarts or stops service: a service or
    systemd module whose name: names it with state restarted or stopped, or
    a systemctl (or, for PostgreSQL, pg_ctl/pg_ctlcluster) command."""
    body = "\n".join(chunk.split("\n")[1:])
    svc = re.escape(service)
    if RESTART_STATE.search(body) and re.search(rf"(?m)^\s*name:\s*['\"]?[^\n]*{svc}", body):
        return True
    if re.search(rf"systemctl\s+(?:-[\w-]+\s+)*(?:restart|stop|try-restart|reload-or-restart|kill)\b[^\n]*{svc}", body):
        return True
    return service == "postgresql" and bool(re.search(r"pg_ctl(?:cluster)?\b[^\n]*\b(?:restart|stop)\b", body))


def _chunks(text):
    """Tasks or handlers of a file, one per `- name:` item."""
    return [c for c in re.split(r"(?m)^(?=\s*- name:)", uncomment(text)) if c.lstrip().startswith("- name:")]


def restart_roles(tree, group, services, roles=None):
    """{role: [services]} for the roles of group that can restart or stop one
    of services when they run: a task of the role (or of a role it
    includes) does, or notifies a handler, of any role in the play, that
    does."""
    _, order, _ = group_plays(tree, group)
    roles = roles or Roles(tree)
    topics, direct = {}, {}
    for role in order:
        for sub in ("handlers", "tasks"):
            for path in tree.walk(f"{ROLES}/{role}/{sub}"):
                if not path.endswith((".yml", ".yaml")):
                    continue
                for chunk in _chunks(tree.text(path)):
                    for service in services:
                        if not _restarts(chunk, service):
                            continue
                        if sub == "handlers":
                            for topic in _topics(chunk, handlers=True):
                                topics.setdefault(topic, set()).add(service)
                        else:
                            direct.setdefault(role, set()).add(service)
    found = {}
    for role in order:
        seen, stack = {role}, [role]
        while stack:
            name = stack.pop()
            hit = set(direct.get(name, ()))
            for path in tree.walk(f"{ROLES}/{name}/tasks"):
                if path.endswith((".yml", ".yaml")):
                    for topic in _topics(uncomment(tree.text(path)), handlers=False):
                        hit |= topics.get(topic, set())
            if hit:
                found.setdefault(role, set()).update(hit)
            for included in roles.own(name)[2]:
                if included not in seen:
                    seen.add(included)
                    stack.append(included)
    return {role: sorted(v) for role, v in found.items()}


def changed(old, new, deps=None):
    """Roles whose content differs between two group_hashes results (old
    may be a host's record, or None when nothing is known), plus the roles
    those need (dependencies), and theirs in turn. {"all": bool, "roles":
    [...]} in play order."""
    order = new["order"]
    if (not old or old.get("format_version") != new["format_version"] or old.get("group") != new["group"]
            or old.get("globals") != new["globals"]):
        return {"all": True, "roles": list(order)}
    picked = {r for r in order if old.get("roles", {}).get(r) != new["roles"][r]}
    stack = list(picked)
    while stack:
        for role in set((deps or {}).get(stack.pop(), ())) - picked:
            picked.add(role)
            stack.append(role)
    return {"all": False, "roles": [r for r in order if r in picked]}


def tree_for(args):
    if getattr(args, "commit", None):
        return git_tree(args.commit, args.repo)
    return fs_tree(getattr(args, "root", None) or args.repo)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--repo", default=".", help="git checkout (default .)")
    sub = ap.add_subparsers(dest="command", required=True)
    for name in ("hashes", "owners"):
        p = sub.add_parser(name)
        p.add_argument("--group", default="control_plane", choices=GROUPS)
        src = p.add_mutually_exclusive_group()
        src.add_argument("--commit", help="read the tree of this commit")
        src.add_argument("--root", help="read this checkout's files (default --repo)")
    p = sub.add_parser("changed")
    p.add_argument("--group", default="control_plane", choices=GROUPS)
    p.add_argument("--to", required=True, help="commit to converge to")
    old = p.add_mutually_exclusive_group(required=True)
    old.add_argument("--from", dest="from_", help="commit the host converged last")
    old.add_argument("--record", help="the host's recorded hashes (JSON)")
    p = sub.add_parser("check")
    p.add_argument("--root", help="checkout to check (default --repo)")
    args = ap.parse_args(argv)
    try:
        if args.command == "hashes":
            out = group_hashes(tree_for(args), args.group)
        elif args.command == "owners":
            out = group_owners(tree_for(args), args.group)
        elif args.command == "changed":
            new_tree = git_tree(args.to, args.repo)
            new = group_hashes(new_tree, args.group)
            if args.record:
                with open(args.record, encoding="utf-8") as fh:
                    old = json.load(fh)
            else:
                old = group_hashes(git_tree(args.from_, args.repo), args.group)
            out = changed(old, new, dependencies(new_tree, args.group))
        else:
            tree = fs_tree(args.root or args.repo)
            roles = Roles(tree)
            for group in GROUPS:
                group_owners(tree, group, roles)
            if roles.unresolved:
                for role, refs in sorted(roles.unresolved.items()):
                    for ref in refs:
                        print(f"host_roles: {role}: unresolved reference {ref}", file=sys.stderr)
                return 1
            out = {"ok": True}
    except (RuntimeError, ValueError, OSError) as err:
        print(f"host_roles: {err}", file=sys.stderr)
        return 1
    json.dump(out, sys.stdout, indent=2, sort_keys=True)
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
