from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RolloutInvestigationReadyWebhookPayloadRestoration")


@_attrs_define
class RolloutInvestigationReadyWebhookPayloadRestoration:
    observed_deployment_id: UUID
    http_status: int
    checked_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        observed_deployment_id = str(self.observed_deployment_id)

        http_status = self.http_status

        checked_at = self.checked_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "observed_deployment_id": observed_deployment_id,
                "http_status": http_status,
                "checked_at": checked_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        observed_deployment_id = UUID(d.pop("observed_deployment_id"))

        http_status = d.pop("http_status")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        rollout_investigation_ready_webhook_payload_restoration = cls(
            observed_deployment_id=observed_deployment_id,
            http_status=http_status,
            checked_at=checked_at,
        )

        rollout_investigation_ready_webhook_payload_restoration.additional_properties = d
        return rollout_investigation_ready_webhook_payload_restoration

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
