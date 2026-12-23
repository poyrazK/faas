from typing import Literal

ProblemSandboxJobDefinitionGateComparisonMode = Literal["matched", "strict"]

PROBLEM_SANDBOX_JOB_DEFINITION_GATE_COMPARISON_MODE_VALUES: set[ProblemSandboxJobDefinitionGateComparisonMode] = {
    "matched",
    "strict",
}


def check_problem_sandbox_job_definition_gate_comparison_mode(
    value: str,
) -> ProblemSandboxJobDefinitionGateComparisonMode:
    if value in PROBLEM_SANDBOX_JOB_DEFINITION_GATE_COMPARISON_MODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROBLEM_SANDBOX_JOB_DEFINITION_GATE_COMPARISON_MODE_VALUES!r}"
    )
