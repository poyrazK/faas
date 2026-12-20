from typing import Literal

ProblemSandboxJobDefinitionGateOutcome = Literal["failed", "not_evaluated"]

PROBLEM_SANDBOX_JOB_DEFINITION_GATE_OUTCOME_VALUES: set[ProblemSandboxJobDefinitionGateOutcome] = {
    "failed",
    "not_evaluated",
}


def check_problem_sandbox_job_definition_gate_outcome(value: str) -> ProblemSandboxJobDefinitionGateOutcome:
    if value in PROBLEM_SANDBOX_JOB_DEFINITION_GATE_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROBLEM_SANDBOX_JOB_DEFINITION_GATE_OUTCOME_VALUES!r}"
    )
