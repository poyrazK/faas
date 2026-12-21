from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.ai_agent_trial_request_suite_version import (
    AIAgentTrialRequestSuiteVersion,
    check_ai_agent_trial_request_suite_version,
)

T = TypeVar("T", bound="AIAgentTrialRequestSuite")


@_attrs_define
class AIAgentTrialRequestSuite:
    version: AIAgentTrialRequestSuiteVersion
    order: int
    refund_cents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version: int = self.version

        order = self.order

        refund_cents = self.refund_cents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "order": order,
                "refund_cents": refund_cents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        version = check_ai_agent_trial_request_suite_version(d.pop("version"))

        order = d.pop("order")

        refund_cents = d.pop("refund_cents")

        ai_agent_trial_request_suite = cls(
            version=version,
            order=order,
            refund_cents=refund_cents,
        )

        ai_agent_trial_request_suite.additional_properties = d
        return ai_agent_trial_request_suite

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
