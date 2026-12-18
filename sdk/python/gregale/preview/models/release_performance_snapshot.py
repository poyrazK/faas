from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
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

if TYPE_CHECKING:
    from ..models.debug_compare_response import DebugCompareResponse
    from ..models.debug_compare_trace_breakdown import DebugCompareTraceBreakdown


T = TypeVar("T", bound="ReleasePerformanceSnapshot")


@_attrs_define
class ReleasePerformanceSnapshot:
    """An immutable performance comparison with its saved evidence and any retention deadlines."""

    id: UUID
    baseline_deployment_id: UUID
    target_deployment_id: UUID
    observed_at: datetime.datetime
    saved_at: datetime.datetime
    comparison: DebugCompareResponse
    """POST response from /v1/apps/{slug}/debug/compare."""
    trace_breakdowns: list[DebugCompareTraceBreakdown]
    rollout_stage_id: UUID | Unset = UNSET
    """Recorded stage ID for an automatic canary-stage snapshot."""
    promotion_id: UUID | Unset = UNSET
    """Recorded promotion ID for an automatic 100% traffic snapshot."""
    capture_source: ReleasePerformanceCaptureSource | Unset = UNSET
    """How the saved performance comparison was captured."""
    evidence_status: ReleasePerformanceEvidenceStatus | Unset = UNSET
    """Whether the comparison has enough settled request evidence to report a result."""
    minimum_requests: int | Unset = UNSET
    """Minimum request count per side for a route in an automatic capture."""
    baseline_evidence_expires_at: datetime.datetime | Unset = UNSET
    target_evidence_expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        baseline_deployment_id = str(self.baseline_deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        observed_at = self.observed_at.isoformat()

        saved_at = self.saved_at.isoformat()

        comparison = self.comparison.to_dict()

        trace_breakdowns = []
        for trace_breakdowns_item_data in self.trace_breakdowns:
            trace_breakdowns_item = trace_breakdowns_item_data.to_dict()
            trace_breakdowns.append(trace_breakdowns_item)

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

        minimum_requests = self.minimum_requests

        baseline_evidence_expires_at: str | Unset = UNSET
        if not isinstance(self.baseline_evidence_expires_at, Unset):
            baseline_evidence_expires_at = self.baseline_evidence_expires_at.isoformat()

        target_evidence_expires_at: str | Unset = UNSET
        if not isinstance(self.target_evidence_expires_at, Unset):
            target_evidence_expires_at = self.target_evidence_expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "baseline_deployment_id": baseline_deployment_id,
                "target_deployment_id": target_deployment_id,
                "observed_at": observed_at,
                "saved_at": saved_at,
                "comparison": comparison,
                "trace_breakdowns": trace_breakdowns,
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
        if minimum_requests is not UNSET:
            field_dict["minimum_requests"] = minimum_requests
        if baseline_evidence_expires_at is not UNSET:
            field_dict["baseline_evidence_expires_at"] = baseline_evidence_expires_at
        if target_evidence_expires_at is not UNSET:
            field_dict["target_evidence_expires_at"] = target_evidence_expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_response import DebugCompareResponse
        from ..models.debug_compare_trace_breakdown import DebugCompareTraceBreakdown

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        saved_at = datetime.datetime.fromisoformat(d.pop("saved_at"))

        comparison = DebugCompareResponse.from_dict(d.pop("comparison"))

        trace_breakdowns = []
        _trace_breakdowns = d.pop("trace_breakdowns")
        for trace_breakdowns_item_data in _trace_breakdowns:
            trace_breakdowns_item = DebugCompareTraceBreakdown.from_dict(trace_breakdowns_item_data)

            trace_breakdowns.append(trace_breakdowns_item)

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

        minimum_requests = d.pop("minimum_requests", UNSET)

        _baseline_evidence_expires_at = d.pop("baseline_evidence_expires_at", UNSET)
        baseline_evidence_expires_at: datetime.datetime | Unset
        if isinstance(_baseline_evidence_expires_at, Unset):
            baseline_evidence_expires_at = UNSET
        else:
            baseline_evidence_expires_at = datetime.datetime.fromisoformat(_baseline_evidence_expires_at)

        _target_evidence_expires_at = d.pop("target_evidence_expires_at", UNSET)
        target_evidence_expires_at: datetime.datetime | Unset
        if isinstance(_target_evidence_expires_at, Unset):
            target_evidence_expires_at = UNSET
        else:
            target_evidence_expires_at = datetime.datetime.fromisoformat(_target_evidence_expires_at)

        release_performance_snapshot = cls(
            id=id,
            baseline_deployment_id=baseline_deployment_id,
            target_deployment_id=target_deployment_id,
            observed_at=observed_at,
            saved_at=saved_at,
            comparison=comparison,
            trace_breakdowns=trace_breakdowns,
            rollout_stage_id=rollout_stage_id,
            promotion_id=promotion_id,
            capture_source=capture_source,
            evidence_status=evidence_status,
            minimum_requests=minimum_requests,
            baseline_evidence_expires_at=baseline_evidence_expires_at,
            target_evidence_expires_at=target_evidence_expires_at,
        )

        release_performance_snapshot.additional_properties = d
        return release_performance_snapshot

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
