from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DatabaseSwitchProbe")


@_attrs_define
class DatabaseSwitchProbe:
    """One HTTP probe and its deployment attribution during production verification."""

    path: str
    status: str
    """Gateway observation. One of verified, failed, unavailable or superseded."""
    duration_ms: int
    checked_at: datetime.datetime
    http_status: int | Unset = UNSET
    observed_deployment_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        status = self.status

        duration_ms = self.duration_ms

        checked_at = self.checked_at.isoformat()

        http_status = self.http_status

        observed_deployment_id: str | Unset = UNSET
        if not isinstance(self.observed_deployment_id, Unset):
            observed_deployment_id = str(self.observed_deployment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "status": status,
                "duration_ms": duration_ms,
                "checked_at": checked_at,
            }
        )
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if observed_deployment_id is not UNSET:
            field_dict["observed_deployment_id"] = observed_deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        status = d.pop("status")

        duration_ms = d.pop("duration_ms")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        http_status = d.pop("http_status", UNSET)

        _observed_deployment_id = d.pop("observed_deployment_id", UNSET)
        observed_deployment_id: UUID | Unset
        if isinstance(_observed_deployment_id, Unset):
            observed_deployment_id = UNSET
        else:
            observed_deployment_id = UUID(_observed_deployment_id)

        database_switch_probe = cls(
            path=path,
            status=status,
            duration_ms=duration_ms,
            checked_at=checked_at,
            http_status=http_status,
            observed_deployment_id=observed_deployment_id,
        )

        database_switch_probe.additional_properties = d
        return database_switch_probe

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
