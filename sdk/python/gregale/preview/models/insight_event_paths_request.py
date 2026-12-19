from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="InsightEventPathsRequest")


@_attrs_define
class InsightEventPathsRequest:
    """Insight event paths request."""

    event: str
    from_: datetime.datetime
    until: datetime.datetime

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event": event,
                "from": from_,
                "until": until,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event = d.pop("event")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        insight_event_paths_request = cls(
            event=event,
            from_=from_,
            until=until,
        )

        return insight_event_paths_request
