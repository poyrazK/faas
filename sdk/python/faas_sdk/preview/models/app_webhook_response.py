from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.app_webhook_response_delivery_format import (
    AppWebhookResponseDeliveryFormat,
    check_app_webhook_response_delivery_format,
)
from ..models.app_webhook_response_event_filter_item import (
    AppWebhookResponseEventFilterItem,
    check_app_webhook_response_event_filter_item,
)
from ..models.app_webhook_response_retry_policy import (
    AppWebhookResponseRetryPolicy,
    check_app_webhook_response_retry_policy,
)
from ..models.app_webhook_response_webhook_secret_sealed_masked import (
    AppWebhookResponseWebhookSecretSealedMasked,
    check_app_webhook_response_webhook_secret_sealed_masked,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_webhook_data_change import AppWebhookDataChange


T = TypeVar("T", bound="AppWebhookResponse")


@_attrs_define
class AppWebhookResponse:
    """An outbound webhook subscription. Carries the masked HMAC secret;
    the sealed ciphertext is server-side only.

        Example:
            {'id': '0123456789abcdef0123456789abcdef', 'app_id': 'fedcba9876543210fedcba9876543210', 'account_id':
                '8b1f5e5d-273e-5a18-ae00-58fceba4fe6c', 'target_url': 'https://example.com/hook',
                'webhook_secret_sealed_masked': '***', 'event_filter': ['app.parked', 'app.woken'], 'retry_policy': 'default',
                'delivery_format': 'json', 'enabled': True, 'created_at': '2026-08-06T10:00:00Z', 'updated_at':
                '2026-08-06T10:00:00Z'}

    """

    id: str
    app_id: str
    account_id: UUID
    target_url: str
    webhook_secret_sealed_masked: AppWebhookResponseWebhookSecretSealedMasked
    event_filter: list[AppWebhookResponseEventFilterItem]
    """Subscribed events; an empty filter selects standard platform events. app.health.changed and data_api.change
    require explicit selection."""
    retry_policy: AppWebhookResponseRetryPolicy
    delivery_format: AppWebhookResponseDeliveryFormat
    enabled: bool
    created_at: datetime.datetime
    updated_at: datetime.datetime
    data_change: AppWebhookDataChange | Unset = UNSET
    """Data API row changes a webhook receives (ADR-20261129210000). A change is delivered when any rule matches;
    the delivery's payload is the change event (id, type, time, data)."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        app_id = self.app_id

        account_id = str(self.account_id)

        target_url = self.target_url

        webhook_secret_sealed_masked: str = self.webhook_secret_sealed_masked

        event_filter = []
        for event_filter_item_data in self.event_filter:
            event_filter_item: str = event_filter_item_data
            event_filter.append(event_filter_item)

        retry_policy: str = self.retry_policy

        delivery_format: str = self.delivery_format

        enabled = self.enabled

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        data_change: dict[str, Any] | Unset = UNSET
        if not isinstance(self.data_change, Unset):
            data_change = self.data_change.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app_id": app_id,
                "account_id": account_id,
                "target_url": target_url,
                "webhook_secret_sealed_masked": webhook_secret_sealed_masked,
                "event_filter": event_filter,
                "retry_policy": retry_policy,
                "delivery_format": delivery_format,
                "enabled": enabled,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if data_change is not UNSET:
            field_dict["data_change"] = data_change

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_webhook_data_change import AppWebhookDataChange

        d = dict(src_dict)
        id = d.pop("id")

        app_id = d.pop("app_id")

        account_id = UUID(d.pop("account_id"))

        target_url = d.pop("target_url")

        webhook_secret_sealed_masked = check_app_webhook_response_webhook_secret_sealed_masked(
            d.pop("webhook_secret_sealed_masked")
        )

        event_filter = []
        _event_filter = d.pop("event_filter")
        for event_filter_item_data in _event_filter:
            event_filter_item = check_app_webhook_response_event_filter_item(event_filter_item_data)

            event_filter.append(event_filter_item)

        retry_policy = check_app_webhook_response_retry_policy(d.pop("retry_policy"))

        delivery_format = check_app_webhook_response_delivery_format(d.pop("delivery_format"))

        enabled = d.pop("enabled")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _data_change = d.pop("data_change", UNSET)
        data_change: AppWebhookDataChange | Unset
        if isinstance(_data_change, Unset):
            data_change = UNSET
        else:
            data_change = AppWebhookDataChange.from_dict(_data_change)

        app_webhook_response = cls(
            id=id,
            app_id=app_id,
            account_id=account_id,
            target_url=target_url,
            webhook_secret_sealed_masked=webhook_secret_sealed_masked,
            event_filter=event_filter,
            retry_policy=retry_policy,
            delivery_format=delivery_format,
            enabled=enabled,
            created_at=created_at,
            updated_at=updated_at,
            data_change=data_change,
        )

        app_webhook_response.additional_properties = d
        return app_webhook_response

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
