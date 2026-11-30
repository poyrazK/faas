from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.app_webhook_data_change_rule_ops_item import (
    AppWebhookDataChangeRuleOpsItem,
    check_app_webhook_data_change_rule_ops_item,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_webhook_data_change_rule_when import AppWebhookDataChangeRuleWhen


T = TypeVar("T", bound="AppWebhookDataChangeRule")


@_attrs_define
class AppWebhookDataChangeRule:
    """One table's changes. Ops omitted matches every operation."""

    table: str
    """SCHEMA.TABLE, for example api.orders."""
    ops: list[AppWebhookDataChangeRuleOpsItem] | Unset = UNSET
    """Operations to receive; omit for all."""
    changed: list[str] | Unset = UNSET
    """Updates are delivered only when one of these columns changed; inserts and deletes are unaffected."""
    when: AppWebhookDataChangeRuleWhen | Unset = UNSET
    """Column values the row must hold: the new row for inserts and updates, the old row for deletes. Numbers
    compare by value; a row the event left out (keys-only payloads, truncated rows) matches none."""

    def to_dict(self) -> dict[str, Any]:
        table = self.table

        ops: list[str] | Unset = UNSET
        if not isinstance(self.ops, Unset):
            ops = []
            for ops_item_data in self.ops:
                ops_item: str = ops_item_data
                ops.append(ops_item)

        changed: list[str] | Unset = UNSET
        if not isinstance(self.changed, Unset):
            changed = self.changed

        when: dict[str, Any] | Unset = UNSET
        if not isinstance(self.when, Unset):
            when = self.when.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "table": table,
            }
        )
        if ops is not UNSET:
            field_dict["ops"] = ops
        if changed is not UNSET:
            field_dict["changed"] = changed
        if when is not UNSET:
            field_dict["when"] = when

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_webhook_data_change_rule_when import AppWebhookDataChangeRuleWhen

        d = dict(src_dict)
        table = d.pop("table")

        _ops = d.pop("ops", UNSET)
        ops: list[AppWebhookDataChangeRuleOpsItem] | Unset = UNSET
        if _ops is not UNSET:
            ops = []
            for ops_item_data in _ops:
                ops_item = check_app_webhook_data_change_rule_ops_item(ops_item_data)

                ops.append(ops_item)

        changed = cast(list[str], d.pop("changed", UNSET))

        _when = d.pop("when", UNSET)
        when: AppWebhookDataChangeRuleWhen | Unset
        if isinstance(_when, Unset):
            when = UNSET
        else:
            when = AppWebhookDataChangeRuleWhen.from_dict(_when)

        app_webhook_data_change_rule = cls(
            table=table,
            ops=ops,
            changed=changed,
            when=when,
        )

        return app_webhook_data_change_rule
