from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIChangeWebhookPayload")


@_attrs_define
class DataAPIChangeWebhookPayload:
    """Payload of a data_api.change webhook delivery, the change event the Data API published. Delivery is at least once;
    deduplicate by id.

    """

    id: UUID
    """Stable change event ID."""
    type_: str
    """Change webhook event type containing the schema, table, and row operation."""
    data: Any
    """The change: schema, table, op, key, new, old, changed, sequence and txid."""
    time: datetime.datetime | Unset = UNSET
    test: bool | Unset = UNSET
    """Set on a sample delivery from data-change-test; it describes no real change."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        type_ = self.type_

        data = self.data

        time: str | Unset = UNSET
        if not isinstance(self.time, Unset):
            time = self.time.isoformat()

        test = self.test

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "type": type_,
                "data": data,
            }
        )
        if time is not UNSET:
            field_dict["time"] = time
        if test is not UNSET:
            field_dict["test"] = test

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        type_ = d.pop("type")

        data = d.pop("data")

        _time = d.pop("time", UNSET)
        time: datetime.datetime | Unset
        if isinstance(_time, Unset):
            time = UNSET
        else:
            time = datetime.datetime.fromisoformat(_time)

        test = d.pop("test", UNSET)

        data_api_change_webhook_payload = cls(
            id=id,
            type_=type_,
            data=data,
            time=time,
            test=test,
        )

        data_api_change_webhook_payload.additional_properties = d
        return data_api_change_webhook_payload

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
