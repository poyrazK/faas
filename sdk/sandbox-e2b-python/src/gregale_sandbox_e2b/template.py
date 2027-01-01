"""Template: a sandbox image written in code (ADR-20261225170000 §2).

The builder makes a Dockerfile and an archive of the copied files; Gregale
builds them in a builder microVM, like ``gregale sandbox template publish``.
Written from E2B's public documentation.
"""

from __future__ import annotations

import builtins
import gzip
import hashlib
import io
import json
import os
import posixpath
import re
import stat
import tarfile
import time
from dataclasses import dataclass
from http.client import HTTPException
from typing import Any, Dict, List, Optional, Sequence, Tuple, Union
from urllib.parse import quote as url_quote

from .api import Api, ApiError, to_sandbox_error
from .errors import InvalidArgumentException, NotFoundException, SandboxException, TimeoutException
from .volume import control

#: The most a template's copied files may add up to, before compression.
TEMPLATE_CONTEXT_MAX_BYTES = 100 * 1024 * 1024
_BUILD_TIMEOUT_S = 20 * 60
_POLL_S = 3.0
#: Polls in a row that may fail before a build is given up on: about a minute.
_POLL_FAILURES_MAX = 20
#: Directory entries copy() leaves out unless they are named themselves.
_SKIPPED = {".git", "node_modules", ".venv", "__pycache__"}
_DONE = {"live", "failed", "cancelled", "superseded", "built"}
_CONNECTION = ("api_key", "api_base", "request_timeout", "transport")


@dataclass
class ContextFile:
    path: str
    mode: int
    data: bytes


@dataclass
class RenderedTemplate:
    """A template's Dockerfile, copied files and the name its content gives it."""

    dockerfile: str
    files: List[ContextFile]
    name: str


def _quote(word: str) -> str:
    if re.fullmatch(r"[A-Za-z0-9_@%+=:,./-]+", word):
        return word
    return "'" + word.replace("'", "'\\''") + "'"


def _words(value: Union[str, List[str]]) -> List[str]:
    return [value] if isinstance(value, str) else builtins.list(value)


def _line(value: str, what: str) -> str:
    if not value or re.search(r"[\r\n\0]", value):
        raise InvalidArgumentException(f"{what} must be one line")
    return value


def _json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


class Template:
    """A sandbox image in code. Each method adds a step and answers the
    template::

        image = Template().from_python_image("3.13").apt_install("ffmpeg").pip_install(["pandas"])
        sbx = Sandbox.create(image)  # built once, then reused
    """

    def __init__(self, file_context_path: Optional[str] = None) -> None:
        self._context = file_context_path or os.getcwd()
        self._base = "debian:13-slim"
        self._steps: List[Tuple[Optional[str], str]] = []
        self._user: Optional[str] = None
        self._copies: List[str] = []
        self._start_cmd = ""
        self._ready_cmd = ""
        self._ready_timeout = 60

    def from_image(self, image: str) -> "Template":
        """Starts from an OCI image. It needs a shell (/bin/sh)."""
        if re.search(r"\s", _line(image, "the base image")):
            raise InvalidArgumentException("the base image must be one reference")
        self._base = image
        return self

    def from_python_image(self, version: str = "3.13") -> "Template":
        """Starts from Docker's slim Python image."""
        return self.from_image(f"python:{version}-slim")

    def from_node_image(self, version: str = "24") -> "Template":
        """Starts from Docker's slim Node image."""
        return self.from_image(f"node:{version}-slim")

    def from_debian_image(self, variant: str = "13-slim") -> "Template":
        return self.from_image(f"debian:{variant}")

    def from_ubuntu_image(self, version: str = "24.04") -> "Template":
        return self.from_image(f"ubuntu:{version}")

    def run_cmd(self, command: Union[str, List[str]], user: Optional[str] = None) -> "Template":
        """Runs a shell command, or several joined with &&."""
        commands = _words(command)
        if not commands or any(not c.strip() or "\0" in c for c in commands):
            raise InvalidArgumentException("run_cmd needs a command")
        # The exec form keeps newlines and Dockerfile escapes out of the command.
        return self._step("RUN " + _json(["/bin/sh", "-c", " && ".join(commands)]), user)

    def apt_install(self, packages: Union[str, List[str]]) -> "Template":
        """Installs Debian or Ubuntu packages, as root.

        On a base image with its own non-root user, name that user with
        set_user: a Dockerfile cannot ask for the base's user back.
        """
        names = " ".join(map(_quote, _words(packages)))
        return self.run_cmd(
            "apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "
            f"{names} && rm -rf /var/lib/apt/lists/*",
            user="root",
        )

    def pip_install(self, packages: Union[str, List[str]]) -> "Template":
        """Installs Python packages with pip."""
        return self.run_cmd("pip install --no-cache-dir " + " ".join(map(_quote, _words(packages))))

    def npm_install(self, packages: Union[str, List[str]], g: bool = False, dev: bool = False) -> "Template":
        """Installs npm packages in the working directory, or globally with g."""
        flags = (" -g" if g else "") + (" --save-dev" if dev else "")
        return self.run_cmd(f"npm install{flags} " + " ".join(map(_quote, _words(packages))))

    def set_envs(self, envs: Dict[str, str]) -> "Template":
        """Sets environment variables for later steps and the sessions.

        Values are literal, except that a variable can extend itself:
        {"PATH": "/opt/bin:$PATH"}.
        """
        for key, value in envs.items():
            if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key):
                raise InvalidArgumentException(f"{key!r} is not a variable name")
            if re.search(r"[\r\n\0]", value):
                raise InvalidArgumentException(f"{key} must be one line")
            literal = rf'[\\"]|\$(?!{key}(?![A-Za-z0-9_])|\{{{key}\}})'
            escaped = re.sub(literal, lambda m: "\\" + m.group(0), value)
            self._step(f'ENV {key}="{escaped}"')
        return self

    def set_workdir(self, directory: str) -> "Template":
        """The directory later steps run in."""
        return self._step("WORKDIR " + _line(directory, "the working directory"))

    def set_user(self, user: str) -> "Template":
        """The user later steps run as."""
        self._user = _line(user, "the user")
        return self

    def copy(self, src: str, dest: str) -> "Template":
        """Copies a file, or a directory's contents, from the context directory.

        Inside a directory, .git, node_modules, .venv, __pycache__ and .env
        files are left out; name one itself to copy it.
        """
        rel = os.path.normpath(src).replace(os.sep, "/")
        if os.path.isabs(src) or rel == ".." or rel.startswith("../"):
            raise InvalidArgumentException(f"copy: {src} must be inside the context directory")
        if re.search(r"[*?\[\]]", rel):
            raise InvalidArgumentException(f"copy: {src}: patterns are not supported; name a file or a directory")
        self._copies.append(rel)
        return self._step("COPY " + _json([posixpath.normpath(posixpath.join("context", rel)), _line(dest, "the destination")]))

    def set_start_cmd(self, start: str, ready: str = "", ready_timeout: int = 60) -> "Template":
        """Runs start in the background each time a session boots; the session
        is ready once ready, polled each second, exits 0."""
        self._start_cmd, self._ready_cmd, self._ready_timeout = start, ready, ready_timeout
        return self

    def to_dockerfile(self) -> str:
        """The Dockerfile the steps make."""
        out = [f"FROM {self._base}"]
        # A step without a user keeps the current one: the image's until a
        # step or set_user names another.
        current: Optional[str] = None
        for user, line in [*self._steps, (self._user, "")]:
            if user is not None and user != current:
                out.append(f"USER {user}")
                current = user
            if line:
                out.append(line)
        return "\n".join(out) + "\n"

    def render(self) -> RenderedTemplate:
        """Reads the copied files and names the template by its whole content."""
        files: Dict[str, ContextFile] = {}
        self._total = 0
        for rel in self._copies:
            self._add(files, rel, named=True)
        dockerfile = self.to_dockerfile()
        ordered = sorted(files.values(), key=lambda f: f.path.encode())
        digest = hashlib.sha256()
        fields: List[bytes] = [
            v.encode() for v in ("template-v1", dockerfile, self._start_cmd, self._ready_cmd, str(self._ready_timeout))
        ]
        for f in ordered:
            fields += [f.path.encode(), format(f.mode, "o").encode(), f.data]
        for value in fields:
            digest.update(f"{len(value)}:".encode())
            digest.update(value)
        return RenderedTemplate(dockerfile, ordered, "img-" + digest.hexdigest()[:24])

    def _add(self, files: Dict[str, ContextFile], rel: str, named: bool) -> bool:
        """Whether rel is, or holds, a file that goes into the archive."""
        full = os.path.join(self._context, rel)
        try:
            info = os.lstat(full)
        except FileNotFoundError:
            raise InvalidArgumentException(f"copy: {rel} does not exist in {self._context}") from None
        if stat.S_ISDIR(info.st_mode):
            found = False
            for name in os.listdir(full):
                if name not in _SKIPPED and name != ".env" and not name.startswith(".env."):
                    found = self._add(files, posixpath.normpath(posixpath.join(rel, name)), named=False) or found
            if named and not found:
                # The archive holds files only, so COPY would not find this directory.
                raise InvalidArgumentException(
                    f"copy: {rel} has no files to copy; .git, node_modules, .venv, __pycache__, .env files and links inside a directory are left out"
                )
            return found
        if not stat.S_ISREG(info.st_mode):
            if not named:
                return False  # Links and sockets inside a copied directory.
            raise InvalidArgumentException(f"copy: {rel} is not a regular file or directory")
        path = posixpath.join("context", rel)
        if path in files:
            return True
        self._total += info.st_size
        if self._total > TEMPLATE_CONTEXT_MAX_BYTES:
            raise InvalidArgumentException(f"copy: the files are over {TEMPLATE_CONTEXT_MAX_BYTES} bytes (TEMPLATE_CONTEXT_MAX_BYTES)")
        with open(full, "rb") as fh:
            files[path] = ContextFile(path, 0o755 if info.st_mode & 0o111 else 0o644, fh.read())
        return True

    def _step(self, line: str, user: Optional[str] = None) -> "Template":
        self._steps.append((user or self._user, line))
        return self

    @staticmethod
    def build(
        template: "Template",
        name: str,
        build_timeout: float = _BUILD_TIMEOUT_S,
        poll: float = _POLL_S,
        *,
        tags: Union[str, Sequence[str], None] = None,
        **opts: Any,
    ) -> Dict[str, Any]:
        """Builds the template under a name of your own and waits for it.

        A tag, in the name ("web:v2") or in tags, names this build: start it
        with Sandbox.create("web:v2"). A build with tags alone leaves what
        the plain name starts; one without starts from the plain name.

        Like every static method here, it takes the connection options
        (api_key, api_base, request_timeout, transport) and answers the API's
        JSON.
        """
        name, version = _split(name)
        wanted = [*([version] if version else []), *([tags] if isinstance(tags, str) else tags or [])]
        for tag in wanted:
            _check_tag(tag)
        info = _find(name, opts) if wanted else None
        if info and info.get("ready") and DEFAULT_TAG not in [*wanted, *_tags(info)]:
            # The plain name keeps what it starts while this build goes live.
            _set_tag(name, DEFAULT_TAG, None, opts)
        built = _publish(name, template, template.render(), build_timeout, poll, opts)
        for tag in wanted:
            _set_tag(name, tag, built["build"]["id"], opts)
        if not wanted and DEFAULT_TAG in _tags(built):
            _delete_tag(name, DEFAULT_TAG, opts)
        elif not wanted:
            return built
        return _find(name, opts) or built

    @staticmethod
    def assign_tags(target_name: str, tags: Union[str, Sequence[str]], **opts: Any) -> Dict[str, Any]:
        """Has tags name the build target_name does: "web:v2" a tag's,
        "web:<build id>" any build's, "web" the one it starts now. Assign
        "default" to choose what the plain name starts, such as to go back."""
        name, version = _split(target_name)
        wanted = [tags] if isinstance(tags, str) else builtins.list(tags)
        for tag in wanted:
            _check_tag(tag)
        build_id: Optional[str] = version
        if not _BUILD_ID.match(version or ""):
            named = _tags(control(opts, f"template {name}", "GET", _path(name)))
            if version and version != DEFAULT_TAG and version not in named:
                raise NotFoundException(f"template {name} has no tag {version}")
            build_id = named.get(version or DEFAULT_TAG)
        for tag in wanted:
            build_id = _set_tag(name, tag, build_id, opts)["build_id"]
        return {"build_id": build_id, "tags": wanted}

    @staticmethod
    def remove_tags(name: str, tags: Union[str, Sequence[str]], **opts: Any) -> None:
        """Removes tags; a build no tag names is kept while it is one of the
        newest. A tag that is not there is left out."""
        for tag in [tags] if isinstance(tags, str) else tags:
            _check_tag(tag)
            _delete_tag(name, tag, opts)

    @staticmethod
    def get_tags(name: str, **opts: Any) -> List[Dict[str, Any]]:
        """The template's tags: {"tag", "build_id", "updated_at"} each."""
        return builtins.list(control(opts, f"template {name}", "GET", _path(name)).get("tags") or [])

    @staticmethod
    def list_builds(name: str, **opts: Any) -> List[Dict[str, Any]]:
        """Gregale only: the template's builds, newest first, with their tags
        and whether sessions can still start from each (available)."""
        return builtins.list(control(opts, f"template {name}", "GET", _path(name) + "/builds").get("items") or [])

    @staticmethod
    def list(**opts: Any) -> List[Dict[str, Any]]:
        """The account's templates, built from code or not."""
        return builtins.list(control(opts, "templates", "GET", "/v1/sandbox-templates").get("items") or [])

    @staticmethod
    def exists(name: str, **opts: Any) -> bool:
        return _find(name, opts) is not None

    @staticmethod
    def delete(name: str, **opts: Any) -> bool:
        """Deletes a template; False when there is none. Running sessions stay."""
        if _find(name, opts) is None:
            return False
        control(opts, f"template {name}", "DELETE", _path(name))
        return True


#: The tag a plain name starts; without it that is the newest build.
DEFAULT_TAG = "default"
_TAG = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$")
_BUILD_ID = re.compile(r"^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")


def _split(ref: str) -> Tuple[str, str]:
    name, _, version = ref.partition(":")
    return name, version


def _check_tag(tag: str) -> None:
    if not _TAG.match(tag) or _BUILD_ID.match(tag.lower()):
        raise InvalidArgumentException(f'"{tag}" is not a tag: use 1-128 letters, digits, dots, underscores and hyphens')


def _tags(info: Dict[str, Any]) -> Dict[str, str]:
    return {t["tag"]: t["build_id"] for t in info.get("tags") or []}


def _tag_path(name: str, tag: str) -> str:
    return f"{_path(name)}/tags/{url_quote(tag, safe='')}"


def _set_tag(name: str, tag: str, build_id: Optional[str], opts: Dict[str, Any]) -> Dict[str, Any]:
    return control(opts, f"template {name}:{tag}", "PUT", _tag_path(name, tag), {"build_id": build_id} if build_id else {})


def _delete_tag(name: str, tag: str, opts: Dict[str, Any]) -> None:
    try:
        Api(**opts).control("DELETE", _tag_path(name, tag))
    except ApiError as err:
        if err.code != "sandbox_template_version_not_found":
            raise to_sandbox_error(err, f"template {name}:{tag}") from err


def _path(name: str) -> str:
    return f"/v1/sandbox-templates/{url_quote(name, safe='')}"


def _archive(rendered: RenderedTemplate) -> bytes:
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.PAX_FORMAT) as tar:
        for f in [ContextFile("Dockerfile", 0o644, rendered.dockerfile.encode()), *rendered.files]:
            info = tarfile.TarInfo(f.path)
            info.size, info.mode = len(f.data), f.mode
            tar.addfile(info, io.BytesIO(f.data))
    return gzip.compress(raw.getvalue(), mtime=0)


def _multipart(boundary: str, source: bytes) -> bytes:
    head = (
        f'--{boundary}\r\nContent-Disposition: form-data; name="dockerfile"\r\n\r\ntrue\r\n'
        f'--{boundary}\r\nContent-Disposition: form-data; name="source"; filename="template.tar.gz"\r\n'
        "Content-Type: application/gzip\r\n\r\n"
    )
    return head.encode() + source + f"\r\n--{boundary}--\r\n".encode()


def _find(name: str, opts: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    try:
        return Api(**opts).control("GET", _path(name))
    except ApiError as err:
        if err.code == "sandbox_template_not_found":
            return None
        raise to_sandbox_error(err, f"template {name}") from err


def _transient(err: BaseException) -> bool:
    """Whether asking again may work: no answer, a busy API or one restarting."""
    cause = err.__cause__ if isinstance(err.__cause__, ApiError) else err
    if isinstance(cause, ApiError):
        return cause.status >= 500 or cause.status in (408, 429)
    # Connection errors are OSErrors; a cut answer is an HTTPException or bad JSON.
    return isinstance(cause, (TimeoutException, OSError, HTTPException, json.JSONDecodeError))


def _wait(name: str, build_id: str, build_timeout: float, poll: float, opts: Dict[str, Any]) -> Dict[str, Any]:
    """Polls until build_id is live. Without an id any build of the name will
    do, because a name made from the content always means the same image. The
    build goes on without this client, so a poll that fails is tried again."""
    until = time.monotonic() + build_timeout
    failures = 0
    while True:
        try:
            info = _find(name, opts)
        except Exception as err:
            failures += 1
            if not _transient(err) or failures >= _POLL_FAILURES_MAX or time.monotonic() >= until:
                raise
            time.sleep(poll)
            continue
        failures = 0
        if info is None:
            raise SandboxException(f"template {name} was deleted while it was building")
        build = info.get("build") or {}
        if not build_id and info.get("ready"):
            return info
        # The API shows only the newest build, so another id means ours lost.
        if build_id and build and build["id"] != build_id:
            raise SandboxException(f"template {name}: build {build_id} was replaced by a newer one, {build['id']}")
        if build and build["status"] in _DONE:
            if build["status"] == "live":
                return info
            raise SandboxException(f"template {name}: build {build['id']} {build['status']}: {build.get('error') or 'no error recorded'}")
        if time.monotonic() >= until:
            raise TimeoutException(f"template {name} is still building after {build_timeout:g} s")
        time.sleep(poll)


def _publish(name: str, template: Template, rendered: RenderedTemplate, build_timeout: float, poll: float, opts: Dict[str, Any], any_build: bool = False) -> Dict[str, Any]:
    source = _archive(rendered)
    commands = {"start_cmd": template._start_cmd, "ready_cmd": template._ready_cmd, "ready_timeout_s": template._ready_timeout}
    info = control(opts, f"template {name}", "PUT", _path(name), commands)
    boundary = "gregale-" + hashlib.sha256(source).hexdigest()
    try:
        build = Api(**opts).control(
            "POST",
            f"/v1/apps/{url_quote(info['app'], safe='')}/deployments",
            body=_multipart(boundary, source),
            content_type=f"multipart/form-data; boundary={boundary}",
        )
    except ApiError as err:
        raise to_sandbox_error(err, f"template {name}") from err
    return _wait(name, "" if any_build else build["id"], build_timeout, poll, opts)


def ensure_template(template: Template, build_timeout: float = _BUILD_TIMEOUT_S, poll: float = _POLL_S, **opts: Any) -> str:
    """The name of the account's template with exactly this content, building
    it if there is none yet. Sandbox.create(template) calls it."""
    rendered = template.render()
    info = _find(rendered.name, opts)
    if info and info.get("ready"):
        return rendered.name
    if info and info.get("build") and info["build"]["status"] not in _DONE:
        _wait(rendered.name, "", build_timeout, poll, opts)
    else:
        _publish_content(template, rendered, build_timeout, poll, opts)
    return rendered.name


def _publish_content(template: Template, rendered: RenderedTemplate, build_timeout: float, poll: float, opts: Dict[str, Any]) -> None:
    """Publishes an image under its content's name.

    At the plan's template limit it deletes the images that never built, which
    no session can use, and tries once more. Images that work are the
    caller's to delete.
    """
    try:
        _publish(rendered.name, template, rendered, build_timeout, poll, opts, any_build=True)
    except SandboxException as err:
        refusal = err.__cause__
        if not isinstance(refusal, ApiError) or refusal.code != "agent_limit" or not _delete_failed_images(opts):
            raise
        _publish(rendered.name, template, rendered, build_timeout, poll, opts, any_build=True)


def _delete_failed_images(opts: Dict[str, Any]) -> bool:
    deleted = False
    for item in Template.list(**opts):
        failed = (item.get("build") or {}).get("status") == "failed"
        if failed and not item.get("ready") and re.fullmatch(r"img-[0-9a-f]{24}", item["name"]):
            deleted = Template.delete(item["name"], **opts) or deleted
    return deleted


def resolve_template(template: Union[str, Template, None], opts: Dict[str, Any]) -> Optional[str]:
    """A template argument as the name the API takes; opts may hold more than
    the connection options."""
    if not isinstance(template, Template):
        return template
    return ensure_template(template, **{k: opts[k] for k in _CONNECTION if opts.get(k) is not None})
