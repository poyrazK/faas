"""Scores a run the way `gregale agent test` does: result.json must match the
agent's result schema and every check of the test case."""

import json
import re
import sys

RESULT = "/work/output/result.json"
REWARD = "/logs/verifier/reward.txt"


def decode(raw):
    def refuse(name):
        raise ValueError(name + " is not JSON")

    return json.loads(raw.decode("utf-8", "replace"), parse_constant=refuse)


def resolve(document, pointer):
    """The value at a JSON pointer (RFC 6901), as (found, value)."""
    value = document
    for token in pointer.split("/")[1:]:
        token = token.replace("~1", "/").replace("~0", "~")
        if isinstance(value, dict) and token in value:
            value = value[token]
        elif isinstance(value, list) and re.fullmatch(r"0|[1-9][0-9]{0,8}", token) and int(token) < len(value):
            value = value[int(token)]
        else:
            return False, None
    return True, value


def equal(a, b):
    """JSON equality: 1 is 1.0, and true is not 1."""
    if isinstance(a, bool) or isinstance(b, bool):
        return a is b
    if isinstance(a, (int, float)) and isinstance(b, (int, float)):
        try:
            return float(a) == float(b)
        except OverflowError:
            return False
    if isinstance(a, dict) and isinstance(b, dict):
        return a.keys() == b.keys() and all(equal(a[key], b[key]) for key in a)
    if isinstance(a, list) and isinstance(b, list):
        return len(a) == len(b) and all(map(equal, a, b))
    return type(a) is type(b) and a == b


def check(expect, document):
    """Why the check does not hold, or None."""
    pointer = json.dumps(expect["pointer"])
    found, value = resolve(document, expect["pointer"])
    if "exists" in expect:
        if found == expect["exists"]:
            return None
        return pointer + (" exists" if found else " is missing")
    if not found:
        return pointer + " is missing"
    if "contains" in expect:
        text = expect["contains"]
        if isinstance(value, str):
            holds = text in value
        elif isinstance(value, list):
            holds = any(isinstance(item, str) and item == text for item in value)
        else:
            return pointer + " is neither a string nor an array"
        return None if holds else pointer + " does not contain " + json.dumps(text)
    return None if equal(expect["equals"], value) else pointer + " has another value"


def evaluate(case, raw):
    """What is wrong with the result; empty when the run passed."""
    if raw is None:
        return ["the run wrote no result.json"]
    if len(raw) > case["max_bytes"]:
        return ["result.json is over %d bytes" % case["max_bytes"]]
    try:
        document = decode(raw)
    except (ValueError, RecursionError):
        return ["result.json is not JSON"]
    if not isinstance(document, dict):
        return ["result.json is not a JSON object"]
    failures = []
    if "schema" in case:
        from jsonschema import Draft202012Validator

        for error in Draft202012Validator(case["schema"]).iter_errors(document):
            at = "".join("/" + str(part) for part in error.absolute_path)
            failures.append("result.json%s does not match the result schema (%s)" % (at, error.validator))
    failures.extend(filter(None, (check(expect, document) for expect in case["expect"])))
    return failures


def main(case_file, result_file, reward_file):
    with open(case_file, encoding="utf-8") as f:
        case = json.load(f)
    try:
        with open(result_file, "rb") as f:
            raw = f.read(case["max_bytes"] + 1)
    except OSError:
        raw = None
    failures = evaluate(case, raw)
    print("\n".join(failures) or "every check passed")
    with open(reward_file, "w", encoding="utf-8") as f:
        f.write("0\n" if failures else "1\n")


if __name__ == "__main__":
    main(*(sys.argv[1:] or ["/tests/case.json", RESULT, REWARD]))
