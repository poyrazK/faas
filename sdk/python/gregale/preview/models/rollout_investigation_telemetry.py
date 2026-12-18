from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollout_investigation_telemetry_status import (
    RolloutInvestigationTelemetryStatus,
    check_rollout_investigation_telemetry_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RolloutInvestigationTelemetry")


@_attrs_define
class RolloutInvestigationTelemetry:
    """Availability of exact-request evidence and bounded counts collected by the investigator."""

    status: RolloutInvestigationTelemetryStatus
    log_count: int
    span_count: int
    evidence_path: str | Unset = UNSET
    """Authenticated debugger API path for the exact failed request."""
    dashboard_path: str | Unset = UNSET
    """Signed-in debugger path for the exact failed request."""
    expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        log_count = self.log_count

        span_count = self.span_count

        evidence_path = self.evidence_path

        dashboard_path = self.dashboard_path

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "log_count": log_count,
                "span_count": span_count,
            }
        )
        if evidence_path is not UNSET:
            field_dict["evidence_path"] = evidence_path
        if dashboard_path is not UNSET:
            field_dict["dashboard_path"] = dashboard_path
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_rollout_investigation_telemetry_status(d.pop("status"))

        log_count = d.pop("log_count")

        span_count = d.pop("span_count")

        evidence_path = d.pop("evidence_path", UNSET)

        dashboard_path = d.pop("dashboard_path", UNSET)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        rollout_investigation_telemetry = cls(
            status=status,
            log_count=log_count,
            span_count=span_count,
            evidence_path=evidence_path,
            dashboard_path=dashboard_path,
            expires_at=expires_at,
        )

        rollout_investigation_telemetry.additional_properties = d
        return rollout_investigation_telemetry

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
