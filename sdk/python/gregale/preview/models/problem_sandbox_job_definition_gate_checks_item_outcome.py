from typing import Literal

ProblemSandboxJobDefinitionGateChecksItemOutcome = Literal["exceeded", "not_evaluated", "passed"]

PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_OUTCOME_VALUES: set[
    ProblemSandboxJobDefinitionGateChecksItemOutcome
] = {
    "exceeded",
    "not_evaluated",
    "passed",
}


def check_problem_sandbox_job_definition_gate_checks_item_outcome(
    value: str,
) -> ProblemSandboxJobDefinitionGateChecksItemOutcome:
    if value in PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROBLEM_SANDBOX_JOB_DEFINITION_GATE_CHECKS_ITEM_OUTCOME_VALUES!r}"
    )
