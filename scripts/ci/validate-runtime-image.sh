#!/usr/bin/env bash
set -euo pipefail

image_ref=${1:?image reference is required}
runtime_image=${2:?runtime image name is required}
expected_platform=${3:-linux/amd64}

expected_os=${expected_platform%%/*}
expected_arch=${expected_platform##*/}
if [[ "${expected_os}" == "${expected_platform}" || -z "${expected_os}" || -z "${expected_arch}" ]]; then
  echo "expected platform must be OS/ARCH, got ${expected_platform}" >&2
  exit 2
fi

case "${runtime_image}" in
  base-debian-parent)
    # Debian bookworm uses merged-/usr; /bin is a symlink and docker export
    # records the target path as usr/bin/sh.
    required=(etc/passwd usr/bin/sh)
    ;;
  base-minimal)
    required=(etc/passwd bin/busybox bin/sh usr/bin/env usr/bin/dirname usr/bin/basename)
    ;;
  runner-node22|runner-node24)
    required=(etc/passwd usr/local/bin/node)
    ;;
  runner-python312|runner-python313|execution-python-data-v1)
    required=(etc/passwd usr/local/bin/python3)
    ;;
  runner-go124)
    # Go customer artifacts are compiled in the builder and executed
    # directly; the compiler is deliberately absent from the runtime base.
    required=(etc/passwd usr/lib/libc.so.6 usr/lib/ld-linux-x86-64.so.2 lib64)
    ;;
  runner-go124-alpine)
    required=(etc/passwd lib/ld-musl-x86_64.so.1)
    ;;
  sandbox-code-interpreter)
    # ADR-20261027090013 step 14: Python with Jupyter, and the driver
    # guest-init starts on the first code call.
    required=(etc/passwd usr/local/bin/python3 opt/gregale/code-interpreter/driver.py workspace)
    ;;
  sandbox-ubuntu)
    # ADR-20261128180407: glibc, the toolchain agents reach for, app's sudo
    # rule and the workspace.
    required=(etc/passwd etc/sudoers.d/app usr/bin/sudo usr/local/bin/node usr/bin/python3 usr/bin/git usr/bin/rg
      usr/bin/gcc home/app workspace)
    ;;
  sandbox-desktop)
    # ADR-20261124075005 §3: the desktop, its VNC and noVNC servers, the
    # input and screenshot tools, and the one command that drives them.
    required=(etc/passwd usr/bin/python3 usr/local/bin/gregale-desktop usr/bin/Xvfb usr/bin/xfwm4 usr/bin/xfce4-panel usr/bin/xfdesktop usr/bin/dbus-run-session
      usr/bin/x11vnc usr/bin/websockify usr/share/novnc/vnc.html usr/share/novnc/index.html usr/bin/xdotool
      usr/bin/wmctrl usr/bin/chromium usr/bin/localc usr/bin/lowriter usr/local/bin/libreoffice usr/local/bin/localc
      usr/lib/libreoffice/share/registry/gregale.xcd etc/xdg/mimeapps.list workspace)
    ;;
  agent-base)
    # ADR-20261027090010 §2: the preset harnesses, their catalog, and the tools agents
    # expect in a checkout.
    required=(etc/passwd usr/local/bin/node usr/local/bin/codex usr/local/bin/claude usr/local/bin/opencode
      usr/bin/git usr/bin/rg usr/share/faas/agent-presets.json work/output
      usr/local/bin/gregale-browser usr/local/bin/playwright-mcp)
    ;;
  *)
    echo "unsupported runtime image ${runtime_image}" >&2
    exit 2
    ;;
esac

actual_platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "${image_ref}")
if [[ "${actual_platform}" != "${expected_platform}" ]]; then
  echo "::error::${image_ref} has platform ${actual_platform}, want ${expected_platform}" >&2
  exit 1
fi

container_id=$(docker create --entrypoint /bin/sh "${image_ref}" -c true)
rootfs_tar=""
rootfs_listing=""
cleanup() {
  docker rm -f "${container_id}" >/dev/null 2>&1 || true
  if [[ -n "${rootfs_tar}" ]]; then
    rm -f "${rootfs_tar}"
  fi
  if [[ -n "${rootfs_listing}" ]]; then
    rm -f "${rootfs_listing}"
  fi
}
trap cleanup EXIT

rootfs_tar=$(mktemp)
docker export "${container_id}" -o "${rootfs_tar}"
rootfs_listing=$(mktemp)
# Materialise the listing before matching. Piping tar into grep -q under
# pipefail makes tar receive SIGPIPE as soon as grep finds a match, which
# falsely turns a present path into a missing-path failure.
tar -tf "${rootfs_tar}" >"${rootfs_listing}"
for path in "${required[@]}"; do
  if ! grep -Eq "^(\./)?${path}(/|$)" "${rootfs_listing}"; then
    echo "::error::${image_ref} is missing /${path}" >&2
    exit 1
  fi
done

# Go handlers are compiled in the builder VM. A compiler in either runtime
# image expands the trusted guest surface and makes old toolchain CVEs part of
# every function base even though no request needs `go build`.
if [[ "${runtime_image}" == runner-go124 || "${runtime_image}" == runner-go124-alpine ]]; then
  if grep -Eq '^(\./)?usr/local/go(/|$)' "${rootfs_listing}"; then
    echo "::error::${image_ref} contains the Go toolchain; compile in builderd and keep it out of the runtime base" >&2
    exit 1
  fi
fi

# The OCI image is also booted as a container here. Runtime bases deliberately
# receive the Firecracker PID 1 binary during imaged's ext4 staging, so this
# checks the shell contract at the OCI boundary and the staged /sbin/init
# contract is checked by the runtime smoke script below.
docker run --rm --platform "${expected_platform}" --entrypoint /bin/sh "${image_ref}" \
  -ceu 'test -x /bin/sh && test -r /etc/passwd'
# Railpack emits /bin/bash -c entrypoints, including for its shell provider.
# Execute Bash to check its loader and shared libraries as well as its path.
docker run --rm --platform "${expected_platform}" --entrypoint /bin/bash "${image_ref}" \
  -ceu 'test -n "${BASH_VERSION}"'
if [[ "${runtime_image}" == base-minimal ]]; then
  # Railpack's npm and other managed executables use an env shebang. Exercise
  # the full env -> bash exec chain so a present but unusable path also fails CI.
  docker run --rm --platform "${expected_platform}" --entrypoint /usr/bin/env "${image_ref}" \
    bash -ceu 'test -n "${BASH_VERSION}"'
  # mise's npm wrapper invokes dirname before starting Node. Check the actual
  # applet so a copied but incorrectly dispatched BusyBox binary also fails CI.
  dirname_output=$(docker run --rm --platform "${expected_platform}" \
    --entrypoint /usr/bin/dirname "${image_ref}" \
    /mise/installs/node/22.23.2/bin/npm)
  if [[ "${dirname_output}" != /mise/installs/node/22.23.2/bin ]]; then
    echo "::error::${image_ref} has unusable /usr/bin/dirname: ${dirname_output}" >&2
    exit 1
  fi
  basename_output=$(docker run --rm --platform "${expected_platform}" \
    --entrypoint /usr/bin/basename "${image_ref}" \
    /mise/installs/node/22.23.2)
  if [[ "${basename_output}" != 22.23.2 ]]; then
    echo "::error::${image_ref} has unusable /usr/bin/basename: ${basename_output}" >&2
    exit 1
  fi
fi
if [[ "${runtime_image}" == runner-python313 || "${runtime_image}" == execution-python-data-v1 || "${runtime_image}" == sandbox-code-interpreter ]]; then
  python_minor=$(docker run --rm --platform "${expected_platform}" \
    --entrypoint /usr/local/bin/python3 "${image_ref}" \
    -c 'import sys; print(f"{sys.version_info.major}.{sys.version_info.minor}")')
  if [[ "${python_minor}" != 3.13 ]]; then
    echo "::error::${image_ref} has Python ${python_minor}, want Python 3.13" >&2
    exit 1
  fi
fi
if [[ "${runtime_image}" == execution-python-data-v1 ]]; then
  # Match tenant uid, isolation flags, and the guest's numerical thread cap.
  # This also proves the packages work without downloads or writable rootfs.
  docker run --rm --platform "${expected_platform}" --network none --read-only \
    --user 1000:1000 -e OPENBLAS_NUM_THREADS=1 -e OMP_NUM_THREADS=1 \
    -e MKL_NUM_THREADS=1 -e NUMEXPR_NUM_THREADS=1 \
    --entrypoint /usr/local/bin/python3 "${image_ref}" -I -c '
import importlib.metadata, importlib.util, json, pathlib
manifest = json.loads(pathlib.Path("/usr/share/faas/execution-profile.json").read_text())
marker = json.loads(pathlib.Path("/etc/faas/execution.json").read_text())
assert manifest["profile"] == marker["profile"] == "python-data-v1"
assert marker["kind"] == "execution" and marker["version"] == 1
for package, expected in manifest["packages"].items():
    assert importlib.metadata.version(package) == expected, package
assert importlib.util.find_spec("pip") is None
import numpy, pandas
assert int(pandas.DataFrame({"x": [1, 2]}).x.sum()) == 3
assert float(numpy.mean([1, 3])) == 2
report = json.loads(pathlib.Path("/usr/share/faas/execution-profile-build.json").read_text())
assert report["installed_bytes"] > 0
print(json.dumps(report))
'
fi
if [[ "${runtime_image}" == sandbox-code-interpreter ]]; then
  # The driver's own tests, against the image's real kernel, as the tenant
  # uid with no network and a read-only rootfs: state, streams, a
  # matplotlib PNG, errors, a timeout, the output cap and separate contexts.
  docker run --rm --platform "${expected_platform}" --network none --read-only --tmpfs /tmp \
    --user 1000:1000 -e HOME=/tmp -e MPLCONFIGDIR=/tmp/matplotlib \
    -v "${PWD}/images/sandbox-code-interpreter:/tmp/driver-src:ro" -w /tmp/driver-src \
    --entrypoint /usr/local/bin/python3 "${image_ref}" -m unittest -v driver_test
  # The driver's tests skip a language whose kernel is missing, so the tenant
  # uid must find every one (ADR-20270101094500).
  docker run --rm --platform "${expected_platform}" --network none --user 1000:1000 --entrypoint /usr/local/bin/python3 "${image_ref}" -c '
import importlib.util
from jupyter_client.kernelspec import KernelSpecManager
assert importlib.util.find_spec("pip") is None, "pip is left in the image"
missing = {"python3", "deno", "bash"} - set(KernelSpecManager().find_kernel_specs())
assert not missing, f"code interpreter kernels are missing: {missing}"
'
fi
if [[ "${runtime_image}" == sandbox-ubuntu ]]; then
  # As the session user with no network (ADR-20261128180407): uid 1000 is app
  # with home /home/app, sudo needs no password, the workspace is writable,
  # and pip may install (the PEP 668 marker is gone).
  docker run --rm --platform "${expected_platform}" --network none --user 1000:1000 \
    --entrypoint /bin/bash "${image_ref}" -euc '
test "$(id -un)" = app
test "$(getent passwd app | cut -d: -f6)" = /home/app
test "$(sudo -n id -u)" = 0
touch /workspace/.validate && rm /workspace/.validate
if ls /usr/lib/python3*/EXTERNALLY-MANAGED >/dev/null 2>&1; then echo "the PEP 668 marker is present" >&2; exit 1; fi
python3 -c "import platform; assert platform.libc_ver()[0] == \"glibc\""
node --version >/dev/null && npm --version >/dev/null
'
fi
if [[ "${runtime_image}" == sandbox-desktop ]]; then
  # gregale-desktop's argument checks, inside the image's own Python, then
  # the real desktop as the tenant uid with no network: ready, a screenshot,
  # input, an app window and both noVNC ports.
  docker run --rm --platform "${expected_platform}" --network none --read-only --user 1000:1000 \
    --tmpfs /scratch:mode=1777 -e TMPDIR=/scratch \
    -v "${PWD}/images/sandbox-desktop:/tmp/desktop-src:ro" -w /tmp/desktop-src \
    --entrypoint /usr/bin/python3 "${image_ref}" -m unittest -v gregale_desktop_test
  bash images/sandbox-desktop/smoke.sh "${image_ref}" "${expected_platform}"
  # Nothing setuid: the microVM is the sandbox (ADR-20261124075005 §3).
  setuid=$(docker run --rm --platform "${expected_platform}" --network none --entrypoint /usr/bin/find "${image_ref}" \
    / -xdev -perm /6000 -type f)
  if [[ -n "${setuid}" ]]; then
    echo "::error::${image_ref} has setuid or setgid files: ${setuid}" >&2
    exit 1
  fi
fi
if [[ "${runtime_image}" == agent-base ]]; then
  # The image must carry this checkout's preset catalog, and every preset must
  # start as the tenant uid with no network and a read-only rootfs, reporting
  # the version the catalog pins.
  image_catalog=$(docker run --rm --platform "${expected_platform}" --entrypoint /bin/cat "${image_ref}" \
    /usr/share/faas/agent-presets.json)
  if [[ "${image_catalog}" != "$(cat pkg/agentpresets/presets.json)" ]]; then
    echo "::error::${image_ref} carries a different agent preset catalog than pkg/agentpresets/presets.json" >&2
    exit 1
  fi
  expected_git_lfs=$(sed -n 's/^ARG GIT_LFS_VERSION=//p' images/agent-base.Dockerfile)
  # Check the shared sandbox tools in the same unprivileged container.
  docker run --rm --platform "${expected_platform}" --network none --read-only --tmpfs /tmp \
    --user 1000:1000 -e HOME=/tmp -e "EXPECTED_GIT_LFS_VERSION=$expected_git_lfs" \
    --entrypoint /usr/bin/python3 "${image_ref}" -I -c '
import base64
import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import sys
import sysconfig
import tempfile
import zipfile

tools = (
    "curl", "gcc", "g++", "make", "ld", "pip", "jq", "ssh", "scp", "openssl", "patch",
    "file", "zip", "unzip", "xz", "zstd", "sqlite3", "dig", "git-lfs",
)
missing = [tool for tool in tools if shutil.which(tool) is None]
assert not missing, ("missing sandbox tools", missing)
git_lfs_version = subprocess.check_output(["git", "lfs", "version"], text=True, timeout=60).split()[0]
assert git_lfs_version == "git-lfs/" + os.environ["EXPECTED_GIT_LFS_VERSION"], git_lfs_version
git_lfs_filter = subprocess.check_output(
    ["git", "config", "--system", "--get", "filter.lfs.process"], text=True, timeout=60
)
assert git_lfs_filter.strip() == "git-lfs filter-process", git_lfs_filter
subprocess.run(["pip", "--version"], check=True, timeout=60)
with tempfile.TemporaryDirectory() as tmp:
    workspace = pathlib.Path(tmp)
    venv = workspace / "venv"
    subprocess.run([sys.executable, "-m", "venv", venv], check=True, timeout=60)

    dist = "gregale_pip_smoke-0.1.dist-info"
    wheel = workspace / "gregale_pip_smoke-0.1-py3-none-any.whl"
    contents = {
        "gregale_pip_smoke.py": b"VALUE = 42\n",
        f"{dist}/METADATA": b"Metadata-Version: 2.1\nName: gregale-pip-smoke\nVersion: 0.1\n",
        f"{dist}/WHEEL": b"Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
    }
    records = []
    with zipfile.ZipFile(wheel, "w") as archive:
        for name, data in contents.items():
            archive.writestr(name, data)
            digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest()).decode().rstrip("=")
            records.append(f"{name},sha256={digest},{len(data)}\n")
        archive.writestr(f"{dist}/RECORD", "".join(records) + f"{dist}/RECORD,,\n")
    python = venv / "bin/python"
    subprocess.run(
        [python, "-m", "pip", "install", "--no-index", "--no-deps", wheel],
        check=True, timeout=60,
    )
    subprocess.run(
        [python, "-I", "-c", "import gregale_pip_smoke; assert gregale_pip_smoke.VALUE == 42"],
        check=True, timeout=60,
    )
    subprocess.run(
        ["gcc", "-I", sysconfig.get_path("include"), "-x", "c", "-", "-o", workspace / "check"],
        input="#include <Python.h>\nint main(void) { return 0; }\n",
        text=True,
        check=True,
        timeout=60,
    )

catalog = json.load(open("/usr/share/faas/agent-presets.json"))
for preset in catalog["presets"]:
    env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": "/tmp", **preset.get("env", {})}
    out = subprocess.run([preset["binary"], "--version"], env=env, capture_output=True, text=True, timeout=60)
    text = out.stdout + out.stderr
    assert out.returncode == 0 and preset["version"] in text, (preset["name"], text)
    print(preset["name"], preset["version"], "ok")
'
  # ADR-20261112121456 phase 2: the sandbox browser starts as the tenant uid
  # on a read-only rootfs with no network and answers CDP through its relay.
  docker run --rm --platform "${expected_platform}" --network none --read-only --tmpfs /tmp \
    --user 1000:1000 -e HOME=/tmp --entrypoint /bin/sh "${image_ref}" -c '
gregale-browser >/tmp/browser.log 2>&1 &
if ! gregale-browser --wait 60; then cat /tmp/browser.log; exit 1; fi
node -e "fetch(\"http://127.0.0.1:9222/json/version\").then(r => r.json()).then(v => { if (!v.webSocketDebuggerUrl.startsWith(\"ws://127.0.0.1:9222/\")) process.exit(1); console.log(\"browser\", v.Browser, \"ok\"); })"
'
fi
echo "OK: ${image_ref} contains the ${runtime_image} rootfs contract"
