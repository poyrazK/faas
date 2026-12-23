from typing import Literal

ProblemSandboxJobDefinitionGateMode = Literal["fail"]

PROBLEM_SANDBOX_JOB_DEFINITION_GATE_MODE_VALUES: set[ProblemSandboxJobDefinitionGateMode] = {
    "fail",
}


def check_problem_sandbox_job_definition_gate_mode(value: str) -> ProblemSandboxJobDefinitionGateMode:
    if value in PROBLEM_SANDBOX_JOB_DEFINITION_GATE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROBLEM_SANDBOX_JOB_DEFINITION_GATE_MODE_VALUES!r}")
