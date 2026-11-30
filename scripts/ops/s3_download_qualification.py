#!/usr/bin/env python3
"""Record and verify release evidence for resumable S3 downloads."""

import argparse
from collections import defaultdict
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


REPO = Path(__file__).resolve().parents[2]
COMMIT = re.compile(r"[0-9a-f]{40}")
BACKEND_ID = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}")
BASE_PACKAGE = "github.com/onebox-faas/faas/pkg/"
LIVE_PACKAGE = BASE_PACKAGE + "objectstorage"
LIVE_TEST = "TestLiveDownloadReleaseQualification"
LIVE_MULTIPART = LIVE_TEST + "/multipart_sha256/SHA256/COMPOSITE/verified_download"
LIVE_CHECKS = {
    "full_object_sha256": LIVE_TEST + "/full_object_sha256/verified_download",
    "multipart_sha256": LIVE_MULTIPART,
    "resume_range": LIVE_MULTIPART + "/resume_range",
}
CI_TESTS = {
    BASE_PACKAGE + "apid/apidserver": ("TestObjectSignedURLE2EMem", "TestObjectSignedURLE2EPG"),
    BASE_PACKAGE + "apid/object": (
        "TestMultipartDownloadChecksumUsesOneRevisionAcrossPages",
        "TestMultipartDownloadResumeUsesPartBoundary",
    ),
    BASE_PACKAGE + "s3gateway": (
        "TestGatewayVerifiedDownloadPinsETagAndRequiresFullChecksum",
        "TestGatewayVerifiedDownloadBindsResumeRange",
    ),
}
JSON_LIMIT = 1 << 20


def require_passing_tests(stream, required):
    """Go reports a successful package even when a required test was skipped."""
    outcomes = defaultdict(list)
    for line in stream:
        if not line.strip():
            continue
        event = json.loads(line)
        if isinstance(event, dict) and event.get("Action") in {"pass", "fail", "skip"}:
            outcomes[event.get("Package"), event.get("Test")].append(event["Action"])
    missing = [name for package, name in required if outcomes[package, name] != ["pass"]]
    if missing:
        raise ValueError("missing required test passes: " + ", ".join(missing))


def read_json(path):
    with path.open("rb") as stream:
        data = stream.read(JSON_LIMIT + 1)
    if len(data) > JSON_LIMIT:
        raise ValueError("qualification input exceeds 1 MiB")
    return data, json.loads(data)


def load_backends(path):
    data, config = read_json(path)
    if not isinstance(config, dict) or not isinstance(config.get("backends"), list):
        raise ValueError("storage configuration must contain a backend list")
    backends = {}
    for backend in config["backends"]:
        if not isinstance(backend, dict):
            raise ValueError("storage configuration contains an invalid backend")
        backend_id = backend.get("id")
        if not isinstance(backend_id, str) or not BACKEND_ID.fullmatch(backend_id):
            raise ValueError("storage configuration contains an invalid backend ID")
        if backend_id in backends:
            raise ValueError(f"storage configuration repeats backend {backend_id}")
        if not isinstance(backend.get("resumable_verified_downloads", False), bool):
            raise ValueError(f"backend {backend_id} has an invalid resume setting")
        backends[backend_id] = backend
    return data, backends


def evidence_identity(backend, commit):
    if backend.get("driver") != "s3":
        raise ValueError("download qualification requires an S3 backend")
    region = backend.get("region")
    if not isinstance(region, str) or not region:
        raise ValueError("download qualification requires a backend region")
    # An isolated project can use its own namespace and credential names.
    # Match the connection settings and credential split used by the release.
    profile = {
        key: backend.get(key, "")
        for key in ("driver", "endpoint", "s3_region", "versioning")
    }
    profile.update({key: backend.get(key, False) for key in ("path_style", "allow_http")})
    profile["split_gateway_credentials"] = any(
        backend.get(key)
        for key in ("gateway_access_key_env", "gateway_secret_key_env", "gateway_session_token_env")
    )
    profile_bytes = json.dumps(profile, sort_keys=True, separators=(",", ":")).encode()
    return {
        "schema_version": 1,
        "backend_id": backend["id"],
        "region": region,
        "commit": commit,
        "provider_profile_sha256": hashlib.sha256(profile_bytes).hexdigest(),
    }


def evidence_path(directory, identity):
    return directory / "{backend_id}-{commit}-{provider_profile_sha256}.json".format(**identity)


def clean_revision():
    status = subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=normal"], cwd=REPO)
    if status:
        raise ValueError("use a clean Git checkout to record commit-specific qualification")
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=REPO, text=True).strip()
    if not COMMIT.fullmatch(commit):
        raise ValueError("could not determine the tested release commit")
    return commit


def record(args):
    if os.environ.get("FAAS_OBJECT_STORAGE_LIVE_TEST") != "1":
        raise ValueError("set FAAS_OBJECT_STORAGE_LIVE_TEST=1 with an isolated provider configuration")
    commit = clean_revision()
    config_bytes, backends = load_backends(args.config)
    backend = backends.get(args.backend)
    if backend is None or backend.get("region") != args.region:
        raise ValueError("the selected backend and region are missing from the isolated configuration")
    identity = evidence_identity(backend, commit)
    destination = evidence_path(args.evidence_dir, identity)
    if destination.exists():
        raise ValueError(f"qualification already recorded at {destination}")

    with tempfile.TemporaryDirectory(prefix="gregale-s3-download-qualification-") as temporary:
        stage = Path(temporary)
        config = stage / "object-storage.json"
        config.write_bytes(config_bytes)
        env = {
            **os.environ,
            "GOFLAGS": "-p=1",
            "GOWORK": "off",
            "FAAS_OBJECT_STORAGE_CONFIG": str(config),
            "FAAS_OBJECT_STORAGE_TEST_BACKEND": args.backend,
            "FAAS_OBJECT_STORAGE_TEST_REGION": args.region,
        }
        # Raw provider errors may contain request details. Only test outcomes
        # are used to create the report.
        with (stage / "test-events.jsonl").open("w+") as stream:
            result = subprocess.run(
                [args.go, "test", "-json", "./pkg/objectstorage", "-run", f"^{LIVE_TEST}$",
                 "-count=1", "-timeout=10m"],
                cwd=REPO, env=env, stdout=stream, stderr=subprocess.STDOUT, check=False,
            )
            stream.seek(0)
            require_passing_tests(stream, [(LIVE_PACKAGE, test) for test in (*LIVE_CHECKS.values(), LIVE_TEST)])
            if result.returncode != 0:
                raise ValueError("the isolated provider qualification failed")

    if clean_revision() != commit:
        raise ValueError("the tested Git revision changed during qualification")
    evidence = {
        **identity,
        "tested_at": datetime.now(timezone.utc).isoformat(),
        "checks": dict.fromkeys(LIVE_CHECKS, "pass"),
    }
    args.evidence_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", dir=args.evidence_dir) as stream:
        json.dump(evidence, stream, indent=2, sort_keys=True)
        stream.write("\n")
        stream.flush()
        os.link(stream.name, destination)
    print(f"Recorded S3 download qualification for {args.backend} in {args.region} at {destination}")


def check(args):
    if not COMMIT.fullmatch(args.commit):
        raise ValueError("supply the full Git SHA of the candidate release")
    _, backends = load_backends(args.config)
    qualified = 0
    for backend_id, backend in backends.items():
        if not backend.get("resumable_verified_downloads"):
            continue
        identity = evidence_identity(backend, args.commit)
        path = evidence_path(args.evidence_dir, identity)
        try:
            _, evidence = read_json(path)
        except FileNotFoundError as exc:
            raise ValueError(f"resume-enabled backend {backend_id} needs qualification evidence at {path}") from exc
        if (not isinstance(evidence, dict)
                or any(evidence.get(key) != value for key, value in identity.items())
                or evidence.get("checks") != dict.fromkeys(LIVE_CHECKS, "pass")):
            raise ValueError(f"qualification evidence does not match backend {backend_id} and the candidate release")
        tested_at = evidence.get("tested_at")
        if not isinstance(tested_at, str) or datetime.fromisoformat(tested_at).tzinfo is None:
            raise ValueError(f"qualification evidence has no valid timestamp for backend {backend_id}")
        qualified += 1
    print(f"S3 download preflight passed for {qualified} resume-enabled backend(s)")


def check_ci(args):
    with args.events.open(encoding="utf-8") as stream:
        require_passing_tests(stream, [(package, test) for package, tests in CI_TESTS.items() for test in tests])
    print("All required S3 signed-download tests passed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(required=True)
    recording = commands.add_parser("record")
    recording.add_argument("--backend", required=True)
    recording.add_argument("--region", required=True)
    recording.add_argument("--go", default="go")
    recording.set_defaults(run=record)
    preflight = commands.add_parser("check")
    preflight.add_argument("--commit", required=True)
    preflight.set_defaults(run=check)
    for command in (recording, preflight):
        command.add_argument("--config", required=True, type=Path)
        command.add_argument("--evidence-dir", required=True, type=Path)
    ci = commands.add_parser("check-ci")
    ci.add_argument("events", type=Path)
    ci.set_defaults(run=check_ci)
    args = parser.parse_args()
    try:
        args.run(args)
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        print(f"S3 download qualification failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
