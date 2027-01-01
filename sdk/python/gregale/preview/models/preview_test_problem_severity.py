from typing import Literal

PreviewTestProblemSeverity = Literal["high", "low", "medium"]

PREVIEW_TEST_PROBLEM_SEVERITY_VALUES: set[PreviewTestProblemSeverity] = {
    "high",
    "low",
    "medium",
}


def check_preview_test_problem_severity(value: str) -> PreviewTestProblemSeverity:
    if value in PREVIEW_TEST_PROBLEM_SEVERITY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_TEST_PROBLEM_SEVERITY_VALUES!r}")
