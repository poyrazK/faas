from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_traffic_measurement_status import (
    PostgresMigrationTrafficMeasurementStatus,
    check_postgres_migration_traffic_measurement_status,
)

T = TypeVar("T", bound="PostgresMigrationTrafficMeasurement")


@_attrs_define
class PostgresMigrationTrafficMeasurement:
    """Whether an enabled workload produced evidence for the current rehearsal."""

    status: PostgresMigrationTrafficMeasurementStatus
    code: str
    """Reason for the traffic measurement status."""
    next_action: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        next_action = self.next_action

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "next_action": next_action,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_migration_traffic_measurement_status(d.pop("status"))

        code = d.pop("code")

        next_action = d.pop("next_action")

        postgres_migration_traffic_measurement = cls(
            status=status,
            code=code,
            next_action=next_action,
        )

        postgres_migration_traffic_measurement.additional_properties = d
        return postgres_migration_traffic_measurement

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
