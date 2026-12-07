from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="EventLossPromotionPolicy")


@_attrs_define
class EventLossPromotionPolicy:
    """Opt-in retained-event check at the production traffic write. The proposed subscription set comes from the target
    deployment.

    """

    from_: datetime.datetime
    """Inclusive platform acceptance timestamp."""
    until: datetime.datetime
    """Exclusive platform acceptance timestamp."""
    max_event_loss: int
    """Maximum examined events that may lose a subscription match."""
    limit: int | Unset = 50
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        max_event_loss = self.max_event_loss

        limit = self.limit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "max_event_loss": max_event_loss,
            }
        )
        if limit is not UNSET:
            field_dict["limit"] = limit

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        max_event_loss = d.pop("max_event_loss")

        limit = d.pop("limit", UNSET)

        event_loss_promotion_policy = cls(
            from_=from_,
            until=until,
            max_event_loss=max_event_loss,
            limit=limit,
        )

        event_loss_promotion_policy.additional_properties = d
        return event_loss_promotion_policy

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
