from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollout_investigation_ready_webhook_payload_repair_lookup_tool import (
    RolloutInvestigationReadyWebhookPayloadRepairLookupTool,
    check_rollout_investigation_ready_webhook_payload_repair_lookup_tool,
)

if TYPE_CHECKING:
    from ..models.rollout_investigation_ready_webhook_payload_repair_lookup_arguments import (
        RolloutInvestigationReadyWebhookPayloadRepairLookupArguments,
    )


T = TypeVar("T", bound="RolloutInvestigationReadyWebhookPayloadRepairLookup")


@_attrs_define
class RolloutInvestigationReadyWebhookPayloadRepairLookup:
    tool: RolloutInvestigationReadyWebhookPayloadRepairLookupTool
    arguments: RolloutInvestigationReadyWebhookPayloadRepairLookupArguments
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tool: str = self.tool

        arguments = self.arguments.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tool": tool,
                "arguments": arguments,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollout_investigation_ready_webhook_payload_repair_lookup_arguments import (
            RolloutInvestigationReadyWebhookPayloadRepairLookupArguments,
        )

        d = dict(src_dict)
        tool = check_rollout_investigation_ready_webhook_payload_repair_lookup_tool(
            d.pop("tool")
        )

        arguments = (
            RolloutInvestigationReadyWebhookPayloadRepairLookupArguments.from_dict(
                d.pop("arguments")
            )
        )

        rollout_investigation_ready_webhook_payload_repair_lookup = cls(
            tool=tool,
            arguments=arguments,
        )

        rollout_investigation_ready_webhook_payload_repair_lookup.additional_properties = d
        return rollout_investigation_ready_webhook_payload_repair_lookup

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
