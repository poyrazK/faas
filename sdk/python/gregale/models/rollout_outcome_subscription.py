from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollout_outcome_subscription_event import (
    RolloutOutcomeSubscriptionEvent,
    check_rollout_outcome_subscription_event,
)
from ..models.rollout_outcome_subscription_status import (
    RolloutOutcomeSubscriptionStatus,
    check_rollout_outcome_subscription_status,
)

T = TypeVar("T", bound="RolloutOutcomeSubscription")


@_attrs_define
class RolloutOutcomeSubscription:
    """An app webhook’s subscription to retained rollout outcomes."""

    app: str
    app_id: UUID
    webhook_id: UUID
    event: RolloutOutcomeSubscriptionEvent
    status: RolloutOutcomeSubscriptionStatus
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        webhook_id = str(self.webhook_id)

        event: str = self.event

        status: str = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "webhook_id": webhook_id,
                "event": event,
                "status": status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        webhook_id = UUID(d.pop("webhook_id"))

        event = check_rollout_outcome_subscription_event(d.pop("event"))

        status = check_rollout_outcome_subscription_status(d.pop("status"))

        rollout_outcome_subscription = cls(
            app=app,
            app_id=app_id,
            webhook_id=webhook_id,
            event=event,
            status=status,
        )

        rollout_outcome_subscription.additional_properties = d
        return rollout_outcome_subscription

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
