from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload")


@_attrs_define
class ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload:
    """Advance warning for pending or waiting follow-up retry items that still hold receipts."""

    event_id: UUID
    """Stable warning identifier shared by recipients and delivery retries."""
    batch_id: UUID
    selection_id: UUID
    incident_id: UUID
    deployment_id: UUID
    """Publisher deployment for the routing incident."""
    target_deployment_id: UUID
    """Subscriber deployment reviewed for the follow-up."""
    observed_at: datetime.datetime
    """When Gregale observed that protection was within one hour of expiry."""
    receipt_protection_until: datetime.datetime
    protected_item_count: int
    """Items that still held receipts when the warning was queued."""
    results_url: str
    """Authenticated relative URL for the selection whose receipt protection is expiring."""
    dashboard_url: str
    """Relative release dashboard URL for this selection with the Protected and waiting filter enabled."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        batch_id = str(self.batch_id)

        selection_id = str(self.selection_id)

        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        target_deployment_id = str(self.target_deployment_id)

        observed_at = self.observed_at.isoformat()

        receipt_protection_until = self.receipt_protection_until.isoformat()

        protected_item_count = self.protected_item_count

        results_url = self.results_url

        dashboard_url = self.dashboard_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "batch_id": batch_id,
                "selection_id": selection_id,
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "target_deployment_id": target_deployment_id,
                "observed_at": observed_at,
                "receipt_protection_until": receipt_protection_until,
                "protected_item_count": protected_item_count,
                "results_url": results_url,
                "dashboard_url": dashboard_url,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        batch_id = UUID(d.pop("batch_id"))

        selection_id = UUID(d.pop("selection_id"))

        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        target_deployment_id = UUID(d.pop("target_deployment_id"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        receipt_protection_until = datetime.datetime.fromisoformat(d.pop("receipt_protection_until"))

        protected_item_count = d.pop("protected_item_count")

        results_url = d.pop("results_url")

        dashboard_url = d.pop("dashboard_url")

        release_event_routing_handler_retry_protection_expiring_webhook_payload = cls(
            event_id=event_id,
            batch_id=batch_id,
            selection_id=selection_id,
            incident_id=incident_id,
            deployment_id=deployment_id,
            target_deployment_id=target_deployment_id,
            observed_at=observed_at,
            receipt_protection_until=receipt_protection_until,
            protected_item_count=protected_item_count,
            results_url=results_url,
            dashboard_url=dashboard_url,
        )

        release_event_routing_handler_retry_protection_expiring_webhook_payload.additional_properties = d
        return release_event_routing_handler_retry_protection_expiring_webhook_payload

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
