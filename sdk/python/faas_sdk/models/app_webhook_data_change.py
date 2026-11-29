from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.app_webhook_data_change_rule import AppWebhookDataChangeRule


T = TypeVar("T", bound="AppWebhookDataChange")


@_attrs_define
class AppWebhookDataChange:
    """Data API row changes a webhook receives (ADR-20261129210000). A change is delivered when any rule matches; the
    delivery's payload is the change event (id, type, time, data).

    """

    rules: list[AppWebhookDataChangeRule]

    def to_dict(self) -> dict[str, Any]:
        rules = []
        for rules_item_data in self.rules:
            rules_item = rules_item_data.to_dict()
            rules.append(rules_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "rules": rules,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_webhook_data_change_rule import AppWebhookDataChangeRule

        d = dict(src_dict)
        rules = []
        _rules = d.pop("rules")
        for rules_item_data in _rules:
            rules_item = AppWebhookDataChangeRule.from_dict(rules_item_data)

            rules.append(rules_item)

        app_webhook_data_change = cls(
            rules=rules,
        )

        return app_webhook_data_change
