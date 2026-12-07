from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_notification_status import (
    PostgresPromotionQueryNotificationStatus,
    check_postgres_promotion_query_notification_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionQueryNotification")


@_attrs_define
class PostgresPromotionQueryNotification:
    """Decision or delivery status for the opted-in promotion regression webhook."""

    status: PostgresPromotionQueryNotificationStatus
    code: str
    event_id: UUID | Unset = UNSET
    """ Stable ID shared by all attempts to deliver the event. """
    delivery_id: UUID | Unset = UNSET
    """ Delivery in the destination app webhook ledger. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        event_id: str | Unset = UNSET
        if not isinstance(self.event_id, Unset):
            event_id = str(self.event_id)

        delivery_id: str | Unset = UNSET
        if not isinstance(self.delivery_id, Unset):
            delivery_id = str(self.delivery_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
            }
        )
        if event_id is not UNSET:
            field_dict["event_id"] = event_id
        if delivery_id is not UNSET:
            field_dict["delivery_id"] = delivery_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_postgres_promotion_query_notification_status(d.pop("status"))

        code = d.pop("code")

        _event_id = d.pop("event_id", UNSET)
        event_id: UUID | Unset
        if isinstance(_event_id, Unset):
            event_id = UNSET
        else:
            event_id = UUID(_event_id)

        _delivery_id = d.pop("delivery_id", UNSET)
        delivery_id: UUID | Unset
        if isinstance(_delivery_id, Unset):
            delivery_id = UNSET
        else:
            delivery_id = UUID(_delivery_id)

        postgres_promotion_query_notification = cls(
            status=status,
            code=code,
            event_id=event_id,
            delivery_id=delivery_id,
        )

        postgres_promotion_query_notification.additional_properties = d
        return postgres_promotion_query_notification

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
