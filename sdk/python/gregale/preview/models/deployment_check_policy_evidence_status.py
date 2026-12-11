from typing import Literal

DeploymentCheckPolicyEvidenceStatus = Literal["failed", "passed", "pending", "policy_changed", "unavailable"]

DEPLOYMENT_CHECK_POLICY_EVIDENCE_STATUS_VALUES: set[DeploymentCheckPolicyEvidenceStatus] = {
    "failed",
    "passed",
    "pending",
    "policy_changed",
    "unavailable",
}


def check_deployment_check_policy_evidence_status(value: str) -> DeploymentCheckPolicyEvidenceStatus:
    if value in DEPLOYMENT_CHECK_POLICY_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_CHECK_POLICY_EVIDENCE_STATUS_VALUES!r}")
