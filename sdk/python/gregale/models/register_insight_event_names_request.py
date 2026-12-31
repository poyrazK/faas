from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="RegisterInsightEventNamesRequest")


@_attrs_define
class RegisterInsightEventNamesRequest:
    """Event names and property keys to register; at least one of either."""

    events: list[str] | Unset = UNSET
    """Event names. Names starting gregale. are reserved."""
    properties: list[str] | Unset = UNSET
    """Property keys."""

    def to_dict(self) -> dict[str, Any]:
        events: list[str] | Unset = UNSET
        if not isinstance(self.events, Unset):
            events = self.events

        properties: list[str] | Unset = UNSET
        if not isinstance(self.properties, Unset):
            properties = self.properties

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if events is not UNSET:
            field_dict["events"] = events
        if properties is not UNSET:
            field_dict["properties"] = properties

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        events = cast(list[str], d.pop("events", UNSET))

        properties = cast(list[str], d.pop("properties", UNSET))

        register_insight_event_names_request = cls(
            events=events,
            properties=properties,
        )

        return register_insight_event_names_request
