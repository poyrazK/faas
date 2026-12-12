from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.staged_preview_route_status import StagedPreviewRouteStatus, check_staged_preview_route_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="StagedPreviewRoute")


@_attrs_define
class StagedPreviewRoute:
    """A saved preview comparison and its zero-traffic production candidate."""

    status: StagedPreviewRouteStatus
    checked_at: datetime.datetime
    http_status: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        checked_at = self.checked_at.isoformat()

        http_status = self.http_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "checked_at": checked_at,
            }
        )
        if http_status is not UNSET:
            field_dict["http_status"] = http_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_staged_preview_route_status(d.pop("status"))

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        http_status = d.pop("http_status", UNSET)

        staged_preview_route = cls(
            status=status,
            checked_at=checked_at,
            http_status=http_status,
        )

        staged_preview_route.additional_properties = d
        return staged_preview_route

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
