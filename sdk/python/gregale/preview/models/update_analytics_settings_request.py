from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="UpdateAnalyticsSettingsRequest")


@_attrs_define
class UpdateAnalyticsSettingsRequest:
    """Changes an environment's analytics settings; an omitted field keeps its value."""

    request_events: bool | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        request_events = self.request_events

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if request_events is not UNSET:
            field_dict["request_events"] = request_events

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        request_events = d.pop("request_events", UNSET)

        update_analytics_settings_request = cls(
            request_events=request_events,
        )

        return update_analytics_settings_request
