from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RolloutInvestigationReadyWebhookPayloadRepairLookupArguments")


@_attrs_define
class RolloutInvestigationReadyWebhookPayloadRepairLookupArguments:
    app: str
    promotion_attempt_id: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        rollout_investigation_ready_webhook_payload_repair_lookup_arguments = cls(
            app=app,
            promotion_attempt_id=promotion_attempt_id,
        )

        rollout_investigation_ready_webhook_payload_repair_lookup_arguments.additional_properties = d
        return rollout_investigation_ready_webhook_payload_repair_lookup_arguments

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
