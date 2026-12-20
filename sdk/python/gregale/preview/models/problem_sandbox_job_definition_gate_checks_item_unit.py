from typing import Literal

ProblemSandboxJobDefinitionGateChecksItemUnit = Literal["percent", "percentage_points"]

PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_UNIT_VALUES: set[ProblemSandboxJobDefinitionGateChecksItemUnit] = {
    "percent",
    "percentage_points",
}


def check_problem_sandbox_job_definition_gate_checks_item_unit(
    value: str,
) -> ProblemSandboxJobDefinitionGateChecksItemUnit:
    if value in PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_UNIT_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_UNIT_VALUES!r}"
    )
