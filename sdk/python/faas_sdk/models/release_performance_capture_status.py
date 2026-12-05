from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_performance_capture_status_status import (
    ReleasePerformanceCaptureStatusStatus,
    check_release_performance_capture_status_status,
)
from ..models.release_performance_evidence_status import (
    ReleasePerformanceEvidenceStatus,
    check_release_performance_evidence_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleasePerformanceCaptureStatus")


@_attrs_define
class ReleasePerformanceCaptureStatus:
    """Automatic capture state for a verified full traffic handoff."""

    status: ReleasePerformanceCaptureStatusStatus
    handoff_at: datetime.datetime | Unset = UNSET
    ready_at: datetime.datetime | Unset = UNSET
    """Earliest capture time after the target window settles."""
    snapshot_id: UUID | Unset = UNSET
    """Saved snapshot ID when captured."""
    evidence_status: ReleasePerformanceEvidenceStatus | Unset = UNSET
    """Whether the comparison has enough settled request evidence to report a result."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        handoff_at: str | Unset = UNSET
        if not isinstance(self.handoff_at, Unset):
            handoff_at = self.handoff_at.isoformat()

        ready_at: str | Unset = UNSET
        if not isinstance(self.ready_at, Unset):
            ready_at = self.ready_at.isoformat()

        snapshot_id: str | Unset = UNSET
        if not isinstance(self.snapshot_id, Unset):
            snapshot_id = str(self.snapshot_id)

        evidence_status: str | Unset = UNSET
        if not isinstance(self.evidence_status, Unset):
            evidence_status = self.evidence_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if handoff_at is not UNSET:
            field_dict["handoff_at"] = handoff_at
        if ready_at is not UNSET:
            field_dict["ready_at"] = ready_at
        if snapshot_id is not UNSET:
            field_dict["snapshot_id"] = snapshot_id
        if evidence_status is not UNSET:
            field_dict["evidence_status"] = evidence_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_release_performance_capture_status_status(d.pop("status"))

        _handoff_at = d.pop("handoff_at", UNSET)
        handoff_at: datetime.datetime | Unset
        if isinstance(_handoff_at, Unset):
            handoff_at = UNSET
        else:
            handoff_at = datetime.datetime.fromisoformat(_handoff_at)

        _ready_at = d.pop("ready_at", UNSET)
        ready_at: datetime.datetime | Unset
        if isinstance(_ready_at, Unset):
            ready_at = UNSET
        else:
            ready_at = datetime.datetime.fromisoformat(_ready_at)

        _snapshot_id = d.pop("snapshot_id", UNSET)
        snapshot_id: UUID | Unset
        if isinstance(_snapshot_id, Unset):
            snapshot_id = UNSET
        else:
            snapshot_id = UUID(_snapshot_id)

        _evidence_status = d.pop("evidence_status", UNSET)
        evidence_status: ReleasePerformanceEvidenceStatus | Unset
        if isinstance(_evidence_status, Unset):
            evidence_status = UNSET
        else:
            evidence_status = check_release_performance_evidence_status(_evidence_status)

        release_performance_capture_status = cls(
            status=status,
            handoff_at=handoff_at,
            ready_at=ready_at,
            snapshot_id=snapshot_id,
            evidence_status=evidence_status,
        )

        release_performance_capture_status.additional_properties = d
        return release_performance_capture_status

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
