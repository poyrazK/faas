from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RegressionIncidentSample")


@_attrs_define
class RegressionIncidentSample:
    """One specific failed request captured at detection. The reference remains when the row expires."""

    telemetry_id: UUID
    received_at: datetime.datetime
    http_status: int
    retained: bool
    """Whether the original evidence is available under current debugger retention."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        telemetry_id = str(self.telemetry_id)

        received_at = self.received_at.isoformat()

        http_status = self.http_status

        retained = self.retained

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "telemetry_id": telemetry_id,
                "received_at": received_at,
                "http_status": http_status,
                "retained": retained,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        telemetry_id = UUID(d.pop("telemetry_id"))

        received_at = datetime.datetime.fromisoformat(d.pop("received_at"))

        http_status = d.pop("http_status")

        retained = d.pop("retained")

        regression_incident_sample = cls(
            telemetry_id=telemetry_id,
            received_at=received_at,
            http_status=http_status,
            retained=retained,
        )

        regression_incident_sample.additional_properties = d
        return regression_incident_sample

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
