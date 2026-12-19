from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightEventPathAccount")


@_attrs_define
class InsightEventPathAccount:
    """Insight event path account."""

    customer_id: UUID
    started_at: datetime.datetime
    events: list[str]
    name: str | Unset = UNSET
    external_ref: str | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        started_at = self.started_at.isoformat()

        events = self.events

        name = self.name

        external_ref = self.external_ref

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "customer_id": customer_id,
                "started_at": started_at,
                "events": events,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if external_ref is not UNSET:
            field_dict["external_ref"] = external_ref

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        events = cast(list[str], d.pop("events"))

        name = d.pop("name", UNSET)

        external_ref = d.pop("external_ref", UNSET)

        insight_event_path_account = cls(
            customer_id=customer_id,
            started_at=started_at,
            events=events,
            name=name,
            external_ref=external_ref,
        )

        return insight_event_path_account
