from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_environment_diagnosis_phase import (
    PreviewEnvironmentDiagnosisPhase,
    check_preview_environment_diagnosis_phase,
)
from ..models.preview_environment_diagnosis_verification_status import (
    PreviewEnvironmentDiagnosisVerificationStatus,
    check_preview_environment_diagnosis_verification_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_configuration_report import PreviewConfigurationReport
    from ..models.preview_environment_failure import PreviewEnvironmentFailure
    from ..models.preview_verification_response import PreviewVerificationResponse
    from ..models.preview_workload_verification import PreviewWorkloadVerification


T = TypeVar("T", bound="PreviewEnvironmentDiagnosis")


@_attrs_define
class PreviewEnvironmentDiagnosis:
    """Read-only diagnosis for the recorded PR head."""

    commit_sha: str
    phase: PreviewEnvironmentDiagnosisPhase
    verification_status: PreviewEnvironmentDiagnosisVerificationStatus
    verification: PreviewVerificationResponse | Unset = UNSET
    """The response check recorded against a specific preview deployment and commit."""
    workload_verifications: list[PreviewWorkloadVerification] | Unset = UNSET
    """Required native HTTP checks for the selected deployments in a multi-workload PR preview."""
    configuration_preflight: PreviewConfigurationReport | Unset = UNSET
    """Metadata-only configuration diagnosis for a single-app PR preview head."""
    failure: PreviewEnvironmentFailure | Unset = UNSET
    """A recorded setup, workload deployment, or application response failure."""
    next_action: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        commit_sha = self.commit_sha

        phase: str = self.phase

        verification_status: str = self.verification_status

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        workload_verifications: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.workload_verifications, Unset):
            workload_verifications = []
            for workload_verifications_item_data in self.workload_verifications:
                workload_verifications_item = workload_verifications_item_data.to_dict()
                workload_verifications.append(workload_verifications_item)

        configuration_preflight: dict[str, Any] | Unset = UNSET
        if not isinstance(self.configuration_preflight, Unset):
            configuration_preflight = self.configuration_preflight.to_dict()

        failure: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failure, Unset):
            failure = self.failure.to_dict()

        next_action = self.next_action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "commit_sha": commit_sha,
                "phase": phase,
                "verification_status": verification_status,
            }
        )
        if verification is not UNSET:
            field_dict["verification"] = verification
        if workload_verifications is not UNSET:
            field_dict["workload_verifications"] = workload_verifications
        if configuration_preflight is not UNSET:
            field_dict["configuration_preflight"] = configuration_preflight
        if failure is not UNSET:
            field_dict["failure"] = failure
        if next_action is not UNSET:
            field_dict["next_action"] = next_action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_configuration_report import PreviewConfigurationReport
        from ..models.preview_environment_failure import PreviewEnvironmentFailure
        from ..models.preview_verification_response import PreviewVerificationResponse
        from ..models.preview_workload_verification import PreviewWorkloadVerification

        d = dict(src_dict)
        commit_sha = d.pop("commit_sha")

        phase = check_preview_environment_diagnosis_phase(d.pop("phase"))

        verification_status = check_preview_environment_diagnosis_verification_status(d.pop("verification_status"))

        _verification = d.pop("verification", UNSET)
        verification: PreviewVerificationResponse | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PreviewVerificationResponse.from_dict(_verification)

        _workload_verifications = d.pop("workload_verifications", UNSET)
        workload_verifications: list[PreviewWorkloadVerification] | Unset = UNSET
        if _workload_verifications is not UNSET:
            workload_verifications = []
            for workload_verifications_item_data in _workload_verifications:
                workload_verifications_item = PreviewWorkloadVerification.from_dict(workload_verifications_item_data)

                workload_verifications.append(workload_verifications_item)

        _configuration_preflight = d.pop("configuration_preflight", UNSET)
        configuration_preflight: PreviewConfigurationReport | Unset
        if isinstance(_configuration_preflight, Unset):
            configuration_preflight = UNSET
        else:
            configuration_preflight = PreviewConfigurationReport.from_dict(_configuration_preflight)

        _failure = d.pop("failure", UNSET)
        failure: PreviewEnvironmentFailure | Unset
        if isinstance(_failure, Unset):
            failure = UNSET
        else:
            failure = PreviewEnvironmentFailure.from_dict(_failure)

        next_action = d.pop("next_action", UNSET)

        preview_environment_diagnosis = cls(
            commit_sha=commit_sha,
            phase=phase,
            verification_status=verification_status,
            verification=verification,
            workload_verifications=workload_verifications,
            configuration_preflight=configuration_preflight,
            failure=failure,
            next_action=next_action,
        )

        preview_environment_diagnosis.additional_properties = d
        return preview_environment_diagnosis

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
