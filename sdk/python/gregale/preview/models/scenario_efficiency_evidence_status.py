from typing import Literal

ScenarioEfficiencyEvidenceStatus = Literal["available", "mixed_workload", "pending", "traffic_unavailable"]

SCENARIO_EFFICIENCY_EVIDENCE_STATUS_VALUES: set[ScenarioEfficiencyEvidenceStatus] = {
    "available",
    "mixed_workload",
    "pending",
    "traffic_unavailable",
}


def check_scenario_efficiency_evidence_status(value: str) -> ScenarioEfficiencyEvidenceStatus:
    if value in SCENARIO_EFFICIENCY_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SCENARIO_EFFICIENCY_EVIDENCE_STATUS_VALUES!r}")
