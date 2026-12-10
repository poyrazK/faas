from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_performance_capture_source import (
    ReleasePerformanceCaptureSource,
    check_release_performance_capture_source,
)
from ..models.release_performance_evidence_status import (
    ReleasePerformanceEvidenceStatus,
    check_release_performance_evidence_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleasePerformanceSnapshotSummary")


@_attrs_define
class ReleasePerformanceSnapshotSummary:
    """Identifiers, timestamps, and capture details for one saved performance comparison."""

    id: UUID
    baseline_deployment_id: UUID
    target_deployment_id: UUID
    observed_at: datetime.datetime
    saved_at: datetime.datetime
    rollout_stage_id: UUID | Unset = UNSET
    """Recorded stage ID for an automatic canary-stage snapshot."""
    promotion_id: UUID | Unset = UNSET
    """Recorded promotion ID for an automatic 100% traffic snapshot."""
    capture_source: ReleasePerformanceCaptureSource | Unset = UNSET
    """How the saved performance comparison was captured."""
    evidence_status: ReleasePerformanceEvidenceStatus | Unset = UNSET
    """Whether the comparison has enough settled request evidence to report a result."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        baseline_deployment_id = str(self.baseline_deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        observed_at = self.observed_at.isoformat()

        saved_at = self.saved_at.isoformat()

        rollout_stage_id: str | Unset = UNSET
        if not isinstance(self.rollout_stage_id, Unset):
            rollout_stage_id = str(self.rollout_stage_id)

        promotion_id: str | Unset = UNSET
        if not isinstance(self.promotion_id, Unset):
            promotion_id = str(self.promotion_id)

        capture_source: str | Unset = UNSET
        if not isinstance(self.capture_source, Unset):
            capture_source = self.capture_source

        evidence_status: str | Unset = UNSET
        if not isinstance(self.evidence_status, Unset):
            evidence_status = self.evidence_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "baseline_deployment_id": baseline_deployment_id,
                "target_deployment_id": target_deployment_id,
                "observed_at": observed_at,
                "saved_at": saved_at,
            }
        )
        if rollout_stage_id is not UNSET:
            field_dict["rollout_stage_id"] = rollout_stage_id
        if promotion_id is not UNSET:
            field_dict["promotion_id"] = promotion_id
        if capture_source is not UNSET:
            field_dict["capture_source"] = capture_source
        if evidence_status is not UNSET:
            field_dict["evidence_status"] = evidence_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        saved_at = datetime.datetime.fromisoformat(d.pop("saved_at"))

        _rollout_stage_id = d.pop("rollout_stage_id", UNSET)
        rollout_stage_id: UUID | Unset
        if isinstance(_rollout_stage_id, Unset):
            rollout_stage_id = UNSET
        else:
            rollout_stage_id = UUID(_rollout_stage_id)

        _promotion_id = d.pop("promotion_id", UNSET)
        promotion_id: UUID | Unset
        if isinstance(_promotion_id, Unset):
            promotion_id = UNSET
        else:
            promotion_id = UUID(_promotion_id)

        _capture_source = d.pop("capture_source", UNSET)
        capture_source: ReleasePerformanceCaptureSource | Unset
        if isinstance(_capture_source, Unset):
            capture_source = UNSET
        else:
            capture_source = check_release_performance_capture_source(_capture_source)

        _evidence_status = d.pop("evidence_status", UNSET)
        evidence_status: ReleasePerformanceEvidenceStatus | Unset
        if isinstance(_evidence_status, Unset):
            evidence_status = UNSET
        else:
            evidence_status = check_release_performance_evidence_status(_evidence_status)

        release_performance_snapshot_summary = cls(
            id=id,
            baseline_deployment_id=baseline_deployment_id,
            target_deployment_id=target_deployment_id,
            observed_at=observed_at,
            saved_at=saved_at,
            rollout_stage_id=rollout_stage_id,
            promotion_id=promotion_id,
            capture_source=capture_source,
            evidence_status=evidence_status,
        )

        release_performance_snapshot_summary.additional_properties = d
        return release_performance_snapshot_summary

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
