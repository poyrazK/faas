from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_rollout_investigation_status import (
    ProductionRolloutInvestigationStatus,
    check_production_rollout_investigation_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollout_investigation_passing import RolloutInvestigationPassing
    from ..models.rollout_investigation_telemetry import RolloutInvestigationTelemetry


T = TypeVar("T", bound="ProductionRolloutInvestigation")


@_attrs_define
class ProductionRolloutInvestigation:
    """One durable read-only investigation for an exact HTTP 5xx rollout attempt."""

    id: UUID
    status: ProductionRolloutInvestigationStatus
    enqueued_at: datetime.datetime
    completed_at: datetime.datetime | Unset = UNSET
    last_passing: RolloutInvestigationPassing | Unset = UNSET
    """Passing result for the predecessor on the same GET path before cutover."""
    telemetry: RolloutInvestigationTelemetry | Unset = UNSET
    """Availability of exact-request evidence and bounded counts collected by the investigator."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        status: str = self.status

        enqueued_at = self.enqueued_at.isoformat()

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        last_passing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_passing, Unset):
            last_passing = self.last_passing.to_dict()

        telemetry: dict[str, Any] | Unset = UNSET
        if not isinstance(self.telemetry, Unset):
            telemetry = self.telemetry.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "status": status,
                "enqueued_at": enqueued_at,
            }
        )
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if last_passing is not UNSET:
            field_dict["last_passing"] = last_passing
        if telemetry is not UNSET:
            field_dict["telemetry"] = telemetry

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollout_investigation_passing import RolloutInvestigationPassing
        from ..models.rollout_investigation_telemetry import RolloutInvestigationTelemetry

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        status = check_production_rollout_investigation_status(d.pop("status"))

        enqueued_at = datetime.datetime.fromisoformat(d.pop("enqueued_at"))

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        _last_passing = d.pop("last_passing", UNSET)
        last_passing: RolloutInvestigationPassing | Unset
        if isinstance(_last_passing, Unset):
            last_passing = UNSET
        else:
            last_passing = RolloutInvestigationPassing.from_dict(_last_passing)

        _telemetry = d.pop("telemetry", UNSET)
        telemetry: RolloutInvestigationTelemetry | Unset
        if isinstance(_telemetry, Unset):
            telemetry = UNSET
        else:
            telemetry = RolloutInvestigationTelemetry.from_dict(_telemetry)

        production_rollout_investigation = cls(
            id=id,
            status=status,
            enqueued_at=enqueued_at,
            completed_at=completed_at,
            last_passing=last_passing,
            telemetry=telemetry,
        )

        production_rollout_investigation.additional_properties = d
        return production_rollout_investigation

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
