#!/usr/bin/env python3
"""Check a saved, credential-free RAP discovery response against a release profile."""
import argparse
import json
import sys
from collections import Counter
from pathlib import Path
from urllib.parse import urlsplit

INVENTORY = json.loads(Path(__file__).with_name("inventory.json").read_text())
REQUIRED = json.loads(Path(__file__).with_name("required.json").read_text())
TYPES = json.loads(Path(__file__).with_name("types.json").read_text())
INVOKE = "/v1/agent-tools/invoke"


def argument_types(schema):
    """Select the type information, ignoring documentation and value constraints."""
    if not isinstance(schema, dict):
        raise ValueError("expected a schema object")
    shape = {}
    if "type" in schema:
        shape["type"] = schema["type"]
    if "items" in schema:
        shape["items"] = argument_types(schema["items"])
    if "properties" in schema:
        if not isinstance(schema["properties"], dict):
            raise ValueError("expected a property map")
        shape["properties"] = {k: argument_types(v) for k, v in schema["properties"].items()}
    if "additionalProperties" in schema:
        more = schema["additionalProperties"]
        shape["additionalProperties"] = more if isinstance(more, bool) else argument_types(more)
    return shape


def check_schema(name, schema, publications):
    if not isinstance(schema, dict) or schema.get("type") != "object":
        return "expected an object input schema"
    props, required = schema.get("properties"), schema.get("required", [])
    if not isinstance(props, dict) or not isinstance(required, list) or any(
        not isinstance(key, str) or key not in props for key in required
    ):
        return "missing or invalid input properties"
    if name in {"gregale_plan_artifact_upload", "gregale_request_artifact_upload"}:
        fields = {"artifact_id", "bucket_id", "key"}
        optional = {"app"}
        if name == "gregale_request_artifact_upload":
            fields.add("review_id")
            optional.add("approval_id")
        if (set(required) != fields or set(props) != fields | optional
                or schema.get("additionalProperties") is not False):
            return "invalid artifact upload or approval fields"
        for field in {"artifact_id", "bucket_id", "approval_id"} & props.keys():
            if not isinstance(props[field], dict) or props[field].get("format") != "uuid":
                return f"expected a UUID for {field}"
    if name in {"gregale_enqueue", "gregale_enqueue_batch", "gregale_enqueue_after"}:
        if "result_schema" in required or not isinstance(props.get("result_schema"), dict):
            return "missing optional result_schema"
        if publications:
            if "required_artifacts" in required or not isinstance(props.get("required_artifacts"), dict):
                return "missing optional required_artifacts"
            if props["required_artifacts"].get("type") != "array":
                return "expected an array of required_artifacts"
        elif "required_artifacts" in props:
            return "advertises required_artifacts without publication support"
    if name in {"gregale_get_work_contract", "gregale_validate_work_output",
                "gregale_get_work_validation_errors", "gregale_complete_work"}:
        if not {"queue", "claim_id"}.issubset(required):
            return "missing required queue or claim_id"
        if name in {"gregale_validate_work_output", "gregale_complete_work"}:
            if "result" not in props or "result" in required:
                return "missing optional result"
    expected = REQUIRED.get(name)
    if expected is None:
        return "no required argument contract"
    if sorted(required) != sorted(expected):
        return "expected required arguments " + str(expected)
    fields = TYPES.get(name, {})
    missing = set(fields) - set(props)
    if not publications and name in {"gregale_enqueue", "gregale_enqueue_batch", "gregale_enqueue_after"}:
        missing.discard("required_artifacts")
    if missing:
        return "missing input properties " + ", ".join(sorted(missing))
    for field, schema in props.items():
        try:
            actual = argument_types(schema)
        except ValueError:
            return f"invalid schema for {field}"
        # {} deliberately permits arbitrary JSON for payloads and results.
        if field not in fields or actual != fields[field]:
            return f"unexpected argument type for {field}"
    return None


def check(manifest, groups, origin):
    if not isinstance(manifest, dict) or manifest.get("name") != "gregale":
        raise ValueError("expected a Gregale RAP toolset")
    tools = manifest.get("tools")
    if not isinstance(tools, list):
        raise ValueError("expected a list of tools")
    selected = set(groups) | {"core"} if groups else set(INVENTORY)
    expected = {name for group in selected for name in INVENTORY[group]}
    errors, names = [], []
    if manifest.get("endpoint") != origin.rstrip("/") + INVOKE:
        errors.append("invocation endpoint differs from the target API")
    for pos, item in enumerate(tools):
        if not isinstance(item, dict) or not isinstance(item.get("name"), str):
            raise ValueError(f"invalid tool at position {pos}")
        name = item["name"]
        names.append(name)
        if not isinstance(item.get("description"), str) or not item["description"].strip():
            errors.append(f"missing description for {name}")
        issue = check_schema(name, item.get("inputSchema"), "gregale_publish_work_artifact" in expected)
        if issue:
            errors.append(f"{name} {issue}")
    got = set(names)
    report = {
        "expected": len(expected),
        "advertised": len(got),
        "missing": sorted(expected - got),
        "unexpected": sorted(got - expected),
        "duplicate": sorted(name for name, count in Counter(names).items() if count > 1),
        "errors": errors,
    }
    report["ready"] = not any(report[k] for k in ("missing", "unexpected", "duplicate", "errors"))
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--origin", required=True, help="expected API origin, including https://")
    parser.add_argument("--group", choices=sorted(INVENTORY), action="append",
                        help="require exactly core and the named groups, repeatable. Default is all")
    parser.add_argument("manifest", nargs="?", type=argparse.FileType("r"), default=sys.stdin)
    args = parser.parse_args()
    try:
        parsed = urlsplit(args.origin)
        if (not parsed.hostname or parsed.scheme != "https" or parsed.username is not None
                or parsed.path not in ("", "/") or parsed.query or parsed.fragment):
            raise ValueError("expected an HTTPS API origin without credentials or path")
        doc = json.load(args.manifest)
        report = check(doc, args.group, args.origin)
    except (ValueError, OSError, RecursionError) as exc:
        parser.error(str(exc))
    print(json.dumps(report, indent=2, sort_keys=True))
    return 0 if report["ready"] else 1


if __name__ == "__main__":
    sys.exit(main())
